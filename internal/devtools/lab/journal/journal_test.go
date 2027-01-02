package journal_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

var update = flag.Bool("update", false, "rewrite the journal-*.json golden files")

const owner = "iw-lab-0123456789abcdef0123456789abcdef"

const clusterID = "arn:aws:eks:eu-west-1:123456789012:cluster/run-workers"

// ids are the cloud identities journal-cloud.json's journal records.
var ids = map[string]map[string]string{
	"aws": {"account_id": "123456789012", "region": "eu-west-1"},
	"azure": {
		"tenant_id": "11111111-1111-1111-1111-111111111111", "subscription_id": "22222222-2222-2222-2222-222222222222",
		"location": "westeurope", "resource_group_name": "iw-lab-workers",
	},
	"gcp": {"project_id": "iw-lab-project", "project_number": "987654321", "location": "europe-west1"},
}

// roots are the worker root directories of each cloud.
var roots = map[string]string{"aws": "aws", "azure": "azure", "gcp": "gcp"}

func raw(s string) json.RawMessage { return json.RawMessage(s) }

// cloudJournal builds, through Journal, the managed cloud journal of
// journal-cloud.json.
func cloudJournal(t *testing.T, dir string) {
	t.Helper()
	d := &journal.Deployment{
		Schema: journal.Schema, Kind: journal.KindManagedCloudPlatform, Owner: owner, HostingEnvironment: "aws",
		Terraform: "terraform", DefinitionSHA256: strings.Repeat("ab", 32), Parallelism: 3, CleanupSeconds: 3600,
		ExpiresAt: time.Date(2026, 12, 2, 12, 0, 0, 999, time.FixedZone("x", 0)), ProvisionedTestInfrastructure: "managed-cloud-platform",
		Clouds: map[string]*journal.Cloud{},
	}
	for _, name := range []string{"aws", "azure", "gcp"} {
		stages := map[string]string{"cluster": "pending", "deployment": "pending"}
		if name == "aws" {
			stages["platform"] = "pending"
		}
		d.Clouds[name] = &journal.Cloud{
			Root: "/checkout/test/terraform/cloud/workers/" + roots[name], Stages: stages, Identifiers: ids[name],
			Cluster: raw(`{"name": "run-workers", "owned": true}`),
		}
	}
	j, err := journal.Create(dir, d)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []error{
		j.Stage("aws", "platform", "applied", nil),
		j.Record("aws", func(c *journal.Cloud) {
			c.Onboarding = raw(`{"organization": "test-organization", "account": "test-account"}`)
		}),
		j.Stage("aws", "cluster", "applied", func(c *journal.Cloud) {
			c.Cluster = raw(`{"id": "` + clusterID + `", "name": "run-workers", "owned": true}`)
			c.Inventory = []json.RawMessage{raw(`{"kind": "cluster", "id": "` + clusterID +
				`", "scope": "eu-west-1", "owned": true, "owner": "` + owner + `", "lifecycle": "cluster"}`)}
		}),
	} {
		if step != nil {
			t.Fatal(step)
		}
	}
}

func localJournal(t *testing.T, dir string) {
	t.Helper()
	if err := journal.Write(dir, &journal.Deployment{
		Schema: journal.Schema, Owner: owner, HostingEnvironment: "local-machine", CapabilityProfile: "local-machine/policy-workflows", Terraform: "terraform",
	}); err != nil {
		t.Fatal(err)
	}
}

// decoded is a JSON file as generic values, to compare what two writers
// mean regardless of key order.
func decoded(t *testing.T, path string) any {
	t.Helper()
	b, err := repofiles.Read(t, path)
	if err != nil {
		t.Fatal(err)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

// A journal this package writes is byte for byte its golden file,
// journal-<kind>.json, and owner-only.
func TestUnitGoJournalsMatchTheirGolden(t *testing.T) {
	for kind, build := range map[string]func(*testing.T, string){"local": localJournal, "cloud": cloudJournal} {
		dir := t.TempDir()
		build(t, dir)
		written := filepath.Join(dir, journal.File)
		got, err := repofiles.Read(t, written)
		if err != nil {
			t.Fatal(err)
		}
		golden := filepath.Join("internal/devtools/lab/journal/testdata", "journal-"+kind+".json")
		if *update {
			if err := os.WriteFile(filepath.Join(repofiles.Root(t), golden), got, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		want, err := repofiles.Read(t, golden)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Errorf("%s journal:\n%s\ngolden:\n%s", kind, got, want)
		}
		if info, err := os.Stat(written); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Errorf("journal mode %v, %v; want 0600", info.Mode(), err)
		}
	}
}

// A golden journal reads strictly and writes back with nothing lost, and the
// cloud journal's records and redactor read as written.
func TestUnitJournalsRoundTrip(t *testing.T) {
	for _, kind := range []string{"local", "cloud"} {
		src := filepath.Join("internal/devtools/lab/journal/testdata", "journal-"+kind+".json")
		dir := t.TempDir()
		b, err := repofiles.Read(t, src)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, journal.File), b, 0o600); err != nil {
			t.Fatal(err)
		}
		d, err := journal.Read(dir)
		if err != nil {
			t.Fatalf("%s: %v", src, err)
		}
		if d.Owner != owner {
			t.Errorf("%s owner %q", src, d.Owner)
		}
		out := t.TempDir()
		if err := journal.Write(out, d); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(decoded(t, filepath.Join(out, journal.File)), decoded(t, src)) {
			t.Errorf("%s changed in a round trip", src)
		}
	}
	d := readFixture(t, "journal-cloud.json")
	if d.Kind != journal.KindManagedCloudPlatform || d.Clouds["aws"].Stages["platform"] != "applied" ||
		!d.ExpiresAt.Equal(time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)) || len(d.Clouds["aws"].Inventory) != 1 {
		t.Errorf("cloud journal read as %+v", d)
	}
	if got := d.Redactor().Redact(clusterID + " 987654321"); got != "arn:aws:eks:eu-west-1:[account_id]:cluster/run-workers [project_number]" {
		t.Errorf("the journal's redactor gave %q", got)
	}
}

func readFixture(t *testing.T, name string) *journal.Deployment {
	t.Helper()
	dir := t.TempDir()
	b, err := repofiles.Read(t, filepath.Join("internal/devtools/lab/journal/testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, journal.File), b, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := journal.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestUnitReadRefusesForeignJournals(t *testing.T) {
	for name, body := range map[string]string{
		"schema":  `{"schema": 1, "owner": "` + owner + `", "suite": "x", "terraform": "t"}`,
		"owner":   `{"schema": 2, "owner": "someone", "hostingEnvironment": "local-machine", "terraform": "t"}`,
		"unknown": `{"schema": 2, "owner": "` + owner + `", "hostingEnvironment": "local-machine", "terraform": "t", "extra": 1}`,
		"json":    `{"schema":`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, journal.File), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := journal.Read(dir)
		if !errors.Is(err, journal.ErrJournal) && !errors.Is(err, journal.ErrOwner) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := journal.Read(t.TempDir()); err == nil {
		t.Error("read a missing journal")
	}
}

func TestUnitOwners(t *testing.T) {
	a, b := journal.NewOwner(), journal.NewOwner()
	if a == b || len(a) != len("iw-lab-")+32 || journal.CheckOwner(a) != nil {
		t.Errorf("owners %q and %q", a, b)
	}
	for _, bad := range []string{"", "iw-lab-", "unrelated-container", "iw-lab-UPPER", "iw-lab-" + strings.Repeat("a", 61), "iw-lab-a\n"} {
		if err := journal.CheckOwner(bad); !errors.Is(err, journal.ErrOwner) {
			t.Errorf("CheckOwner(%q) = %v", bad, err)
		}
	}
	if err := journal.Write(t.TempDir(), &journal.Deployment{Owner: "someone", HostingEnvironment: "local-machine"}); !errors.Is(err, journal.ErrOwner) {
		t.Errorf("wrote a journal of a foreign owner: %v", err)
	}
	if _, err := journal.Create(filepath.Join(t.TempDir(), "missing"), &journal.Deployment{Owner: owner, HostingEnvironment: "local-machine"}); err == nil {
		t.Error("created a journal below a missing directory")
	}
}

func TestUnitJournalRefusesAnUnknownCloud(t *testing.T) {
	j, err := journal.Create(t.TempDir(), &journal.Deployment{Schema: journal.Schema, Owner: owner, HostingEnvironment: "aws", Clouds: map[string]*journal.Cloud{"aws": {}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Record("other", func(*journal.Cloud) {}); !errors.Is(err, journal.ErrUnknownCloud) {
		t.Errorf("recorded an unknown cloud: %v", err)
	}
	if err := j.Stage("aws", "cluster", "applying", nil); err != nil {
		t.Error(err)
	}
}

func TestUnitOwnershipCarriesTheWorkflowRunAndHostingEnvironment(t *testing.T) {
	d := readFixture(t, "journal-cloud.json")
	d.WorkflowRun = "12345678901234567890"
	got, err := json.Marshal(d.Ownership())
	if err != nil {
		t.Fatal(err)
	}
	want := `{"owner":"` + owner + `","hosting_environment":"` + d.HostingEnvironment + `","expires_at":"2026-12-02T12:00:00Z","labels":{` +
		`"io.infraweave.lab.hosting-environment":"` + d.HostingEnvironment + `","io.infraweave.lab.managed-by":"terraform","io.infraweave.lab.owner":"` + owner + `",` +
		`"io.infraweave.lab.workflow-run":"12345678901234567890"}}`
	if string(got) != want {
		t.Errorf("ownership %s; want %s", got, want)
	}
	if d.CapabilityProfile != "" || strings.Contains(string(got), "capability") {
		t.Errorf("a managed cloud platform deployment is owned by its hosting environment: %s", got)
	}
}

func TestUnitOwnershipOutsideAJobLabelsTheRunLocal(t *testing.T) {
	d := readFixture(t, "journal-cloud.json")
	if got := d.Ownership().Labels[journal.WorkflowRunLabel]; got != "local" {
		t.Errorf("workflow-run label %q; want local", got)
	}
}

func TestUnitWorkflowRunIsLocalOutsideAJob(t *testing.T) {
	for run, want := range map[string]string{"": "local", "not-a-run": "local", "12a": "local", "123456789": "123456789"} {
		got := journal.WorkflowRun(func(k string) string {
			if k != "GITHUB_RUN_ID" {
				t.Errorf("read %s", k)
			}
			return run
		})
		if got != want {
			t.Errorf("GITHUB_RUN_ID=%q gave %q; want %q", run, got, want)
		}
	}
}

// The outcome records carry their keys in a fixed order, with an empty list
// for each kind of resource none remains of.
func TestUnitRecords(t *testing.T) {
	dir := t.TempDir()
	empty := true
	cleanup := journal.Cleanup{
		Owner: owner, Before: &journal.Resources{Containers: []string{"c1"}}, After: &journal.Resources{},
		EmptyState: &empty, Passed: true, PrivateInputsRemoved: true,
	}
	if !cleanup.After.Absent() || cleanup.Before.Absent() {
		t.Error("Absent misreports")
	}
	cleanupRaw := json.RawMessage(`{"passed": true}`)
	result := journal.Result{
		CapabilityProfile: "local-machine/policy-workflows", Revision: "abc", Passed: true, TerraformVersion: "1.17.2",
		Run: &journal.Run{
			Features: "features", Tags: "@policy-workflows", FIPS: true,
			Images: map[string]string{"postgres_image": "p@sha256:00"}, OPA: "v1.0.0",
		},
		Census:  &journal.Census{GherkinFeatureScenarios: 3, Steps: 12},
		Cleanup: &cleanupRaw,
	}
	for name, value := range map[string]any{journal.CleanupFile: cleanup, journal.ResultFile: result} {
		if err := journal.WriteJSON(filepath.Join(dir, name), value); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]string{
		journal.CleanupFile: `{
  "owner": "` + owner + `",
  "before": {
    "containers": [
      "c1"
    ],
    "volumes": [],
    "networks": []
  },
  "after": {
    "containers": [],
    "volumes": [],
    "networks": []
  },
  "emptyState": true,
  "passed": true,
  "privateInputsRemoved": true
}
`,
		journal.ResultFile: `{
  "capabilityProfile": "local-machine/policy-workflows",
  "revision": "abc",
  "dirty": false,
  "passed": true,
  "terraformVersion": "1.17.2",
  "features": "features",
  "tags": "@policy-workflows",
  "parallelJobPartition": "",
  "fips": true,
  "images": {
    "postgres_image": "p@sha256:00"
  },
  "opa": "v1.0.0",
  "gherkinFeatureScenarios": 3,
  "steps": 12,
  "cleanup": {
    "passed": true
  }
}
`,
	} {
		got, err := repofiles.Read(t, filepath.Join(dir, name))
		if err != nil || string(got) != want {
			t.Errorf("%s =\n%s, %v; want\n%s", name, got, err, want)
		}
		var back journal.Result
		var backCleanup journal.Cleanup
		target := any(&back)
		if name == journal.CleanupFile {
			target = &backCleanup
		}
		if err := journal.ReadJSON(filepath.Join(dir, name), target); err != nil {
			t.Errorf("%s reads back: %v", name, err)
		}
	}
	if err := journal.WriteJSON(filepath.Join(dir, "x.json"), func() {}); err == nil {
		t.Error("wrote a value JSON cannot encode")
	}
}

// A managed-cloud-platform deployment serves several capability profiles,
// so its journal names its hosting environment alone: it writes without a
// capabilityProfile key and reads back.
func TestUnitJournalAdmitsADeploymentWithOnlyItsHostingEnvironment(t *testing.T) {
	dir := t.TempDir()
	if err := journal.Write(dir, &journal.Deployment{Schema: journal.Schema, Owner: owner, HostingEnvironment: "aws", Terraform: "terraform"}); err != nil {
		t.Fatal(err)
	}
	written, err := repofiles.Read(t, filepath.Join(dir, journal.File))
	if err != nil {
		t.Fatal(err)
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(written, &keys); err != nil {
		t.Fatal(err)
	}
	if _, ok := keys["capabilityProfile"]; ok || string(keys["hostingEnvironment"]) != `"aws"` {
		t.Errorf("journal keys %v; want hostingEnvironment aws and no capabilityProfile", keys)
	}
	d, err := journal.Read(dir)
	if err != nil || d.HostingEnvironment != "aws" || d.CapabilityProfile != "" {
		t.Errorf("Read = %+v, %v", d, err)
	}
}

// Every journal names its hosting environment: one that names only a
// capability profile, or neither, is neither written nor read.
func TestUnitJournalRefusesADeploymentWithoutAHostingEnvironment(t *testing.T) {
	for name, d := range map[string]journal.Deployment{
		"a capability profile alone": {Schema: journal.Schema, Owner: owner, CapabilityProfile: "local-machine/policy-workflows"},
		"neither":                    {Schema: journal.Schema, Owner: owner},
	} {
		if err := journal.Write(t.TempDir(), &d); !errors.Is(err, journal.ErrJournal) {
			t.Errorf("%s: Write = %v; want ErrJournal", name, err)
		}
		if _, err := journal.Create(t.TempDir(), &d); !errors.Is(err, journal.ErrJournal) {
			t.Errorf("%s: Create = %v; want ErrJournal", name, err)
		}
		dir := t.TempDir()
		raw, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, journal.File), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := journal.Read(dir); !errors.Is(err, journal.ErrJournal) {
			t.Errorf("%s: Read = %v; want ErrJournal", name, err)
		}
	}
}

// The short ID is the first 10 hexadecimal digits of the SHA-256 of the
// owner, the same on every machine that knows the owner.
func TestUnitShortIDIsTenHexOfTheOwnersDigest(t *testing.T) {
	if got := journal.ShortID("iw-lab-0123456789abcdef0123456789abcdef"); got != "4f27ed7b8e" {
		t.Errorf("ShortID = %q, want 4f27ed7b8e", got)
	}
}

func TestUnitJournalNamesItsOwnerAndHostingEnvironment(t *testing.T) {
	j, err := journal.Create(t.TempDir(), &journal.Deployment{Schema: journal.Schema, Owner: owner, HostingEnvironment: "aws"})
	if err != nil {
		t.Fatal(err)
	}
	if j.Owner() != owner || j.HostingEnvironment() != "aws" {
		t.Errorf("journal of %q on %q", j.Owner(), j.HostingEnvironment())
	}
}

func TestUnitWriteReplacesTheJournalWhole(t *testing.T) {
	dir := t.TempDir()
	d := &journal.Deployment{Schema: journal.Schema, Owner: owner, HostingEnvironment: "aws"}
	for _, terraform := range []string{"first", "second"} {
		d.Terraform = terraform
		if err := journal.Write(dir, d); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := journal.Read(dir); err != nil || got.Terraform != "second" {
		t.Errorf("read back %+v: %v", got, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Errorf("the directory holds %v %v, want the journal alone", entries, err)
	}

	// A directory where the journal belongs refuses the rename, and the
	// temporary file is removed.
	held := t.TempDir()
	if err := os.MkdirAll(filepath.Join(held, journal.File, "held"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := journal.Write(held, d); err == nil {
		t.Error("replaced a directory with the journal")
	}
	if entries, err := os.ReadDir(held); err != nil || len(entries) != 1 {
		t.Errorf("the directory holds %v %v after a failed write", entries, err)
	}
	if err := journal.Write(filepath.Join(held, "missing"), d); err == nil {
		t.Error("wrote a journal into a directory that does not exist")
	}
}

// Open continues a written journal: its records reach the file, and a
// Value is a copy its reader cannot change the journal through. A
// directory without a journal is refused.
func TestUnitOpenContinuesAWrittenJournal(t *testing.T) {
	dir := t.TempDir()
	owner := journal.NewOwner()
	if err := journal.Write(dir, &journal.Deployment{
		Schema: journal.Schema, Owner: owner, HostingEnvironment: "aws",
		Clouds: map[string]*journal.Cloud{"aws": {Stages: map[string]string{"worker-cluster": "pending"}}},
	}); err != nil {
		t.Fatal(err)
	}
	j, err := journal.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := j.Stage("aws", "worker-cluster", "applied", nil); err != nil {
		t.Fatal(err)
	}
	v := j.Value()
	v.Owner = "changed"
	v.Clouds["aws"].Stages["worker-cluster"] = "pending"
	if j.Owner() != owner || j.Value().Clouds["aws"].Stages["worker-cluster"] != "applied" {
		t.Errorf("a Value changed the journal: %+v", j.Value())
	}
	read, err := journal.Read(dir)
	if err != nil || read.Clouds["aws"].Stages["worker-cluster"] != "applied" {
		t.Errorf("the file holds %+v %v", read, err)
	}
	if _, err := journal.Open(t.TempDir()); err == nil {
		t.Error("Open read a directory without a journal")
	}
}
