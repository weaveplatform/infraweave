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
	"github.com/weaveplatform/infraweave/test/repofiles"
)

var update = flag.Bool("update", false, "rewrite the journal-*.json golden files")

const owner = "iw-lab-0123456789abcdef0123456789abcdef"

const clusterID = "arn:aws:eks:eu-west-1:123456789012:cluster/lab-workers"

// ids are the cloud journal fixture's provider identifiers.
var ids = map[string]map[string]string{
	"aws": {"account_id": "123456789012", "region": "eu-west-1"},
	"azure": {
		"tenant_id": "11111111-1111-1111-1111-111111111111", "subscription_id": "22222222-2222-2222-2222-222222222222",
		"location": "westeurope", "resource_group_name": "iw-lab-workers",
	},
	"google": {"project_id": "iw-lab-project", "project_number": "987654321", "location": "europe-west1"},
}

func raw(s string) json.RawMessage { return json.RawMessage(s) }

// cloudJournal builds, through Journal, the journal for the Python fixture's
// cloud_journal builds through cloudlab.Journal.
func cloudJournal(t *testing.T, dir string) {
	t.Helper()
	d := &journal.Deployment{
		Schema: journal.Schema, Kind: journal.KindManagedCloudWorkers, Owner: owner, Suite: "workers-multicloud",
		Terraform: "terraform", DefinitionSHA256: strings.Repeat("ab", 32), Parallelism: 3, CleanupSeconds: 3600,
		ExpiresAt: time.Date(2026, 12, 2, 12, 0, 0, 999, time.FixedZone("x", 0)), Platform: "aws",
		Clouds: map[string]*journal.Cloud{},
	}
	for _, name := range []string{"aws", "azure", "google"} {
		stages := map[string]string{"cluster": "pending", "deployment": "pending"}
		if name == "aws" {
			stages["platform"] = "pending"
		}
		d.Clouds[name] = &journal.Cloud{
			Root: "/lab/test/terraform/cloud/workers/" + name, Stages: stages, Identifiers: ids[name],
			Cluster: raw(`{"name": "lab-workers", "owned": true}`),
		}
	}
	j, err := journal.Create(dir, d)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []error{
		j.Stage("aws", "platform", "applied", nil),
		j.Record("aws", func(c *journal.Cloud) { c.Onboarding = raw(`{"organization": "lab", "account": "lab-account"}`) }),
		j.Stage("aws", "cluster", "applied", func(c *journal.Cloud) {
			c.Cluster = raw(`{"id": "` + clusterID + `", "name": "lab-workers", "owned": true}`)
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
	if err := journal.Write(dir, &journal.Deployment{Schema: 1, Owner: owner, Suite: "policies", Terraform: "terraform"}); err != nil {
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

// A journal this package writes is byte for byte its golden file, which
// the Python fixture records on teardown and what it writes
// for the same run.
func TestUnitGoJournalsMatchTheirGoldenAndPythonsMeaning(t *testing.T) {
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
		if python := filepath.Join("internal/devtools/lab/journal/testdata", "labctl-"+kind+".json"); !reflect.DeepEqual(decoded(t, written), decoded(t, python)) {
			t.Errorf("the %s journal means something other than %s", kind, python)
		}
		if info, err := os.Stat(written); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Errorf("journal mode %v, %v; want 0600", info.Mode(), err)
		}
	}
}

// A Python journal reads strictly and writes back with nothing
// lost.
func TestUnitPythonJournalsRoundTrip(t *testing.T) {
	for _, kind := range []string{"local", "cloud"} {
		src := filepath.Join("internal/devtools/lab/journal/testdata", "labctl-"+kind+".json")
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
	d := readFixture(t, "labctl-cloud.json")
	if d.Kind != journal.KindManagedCloudWorkers || d.Clouds["aws"].Stages["platform"] != "applied" ||
		!d.ExpiresAt.Equal(time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)) || len(d.Clouds["aws"].Inventory) != 1 {
		t.Errorf("cloud journal read as %+v", d)
	}
	if got := d.Redactor().Redact(clusterID + " 987654321"); got != "arn:aws:eks:eu-west-1:[account_id]:cluster/lab-workers [project_number]" {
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
		"schema":  `{"schema": 2, "owner": "` + owner + `", "batch": "x", "terraform": "t"}`,
		"owner":   `{"schema": 1, "owner": "someone", "batch": "x", "terraform": "t"}`,
		"unknown": `{"schema": 1, "owner": "` + owner + `", "batch": "x", "terraform": "t", "extra": 1}`,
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
	if err := journal.Write(t.TempDir(), &journal.Deployment{Owner: "someone"}); !errors.Is(err, journal.ErrOwner) {
		t.Errorf("wrote a journal of a foreign owner: %v", err)
	}
	if _, err := journal.Create(filepath.Join(t.TempDir(), "missing"), &journal.Deployment{Owner: owner}); err == nil {
		t.Error("created a journal below a missing directory")
	}
}

func TestUnitConcurrentCloudReceiptClaimsKeepOneCompleteReceipt(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const claims = 12
	type reply struct {
		owner string
		err   error
	}
	start := make(chan struct{})
	results := make(chan reply, claims)
	for range claims {
		go func() {
			id := journal.NewOwner()
			<-start
			err := journal.Claim(dir, journal.Deployment{
				Schema: journal.Schema, Owner: id, Kind: journal.KindManagedCloudWorkers, Suite: "workers-aws",
			})
			results <- reply{owner: id, err: err}
		}()
	}
	close(start)
	var winner string
	for range claims {
		result := <-results
		if result.err == nil {
			if winner != "" {
				t.Fatal("more than one run claimed the directory")
			}
			winner = result.owner
		} else if !errors.Is(result.err, os.ErrExist) {
			t.Fatalf("unexpected claim error: %v", result.err)
		}
	}
	receipt, err := journal.Read(dir)
	if err != nil || winner == "" || receipt.Owner != winner || receipt.Suite != "workers-aws" {
		t.Fatalf("expected the winner's complete receipt, got %+v, %v", receipt, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != journal.File {
		t.Fatalf("expected only the canonical receipt, got %v, %v", entries, err)
	}
}

func TestUnitJournalRefusesAnUnknownCloud(t *testing.T) {
	j, err := journal.Create(t.TempDir(), &journal.Deployment{Schema: 1, Owner: owner, Clouds: map[string]*journal.Cloud{"aws": {}}})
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

func TestUnitOwnership(t *testing.T) {
	d := readFixture(t, "labctl-cloud.json")
	got, err := json.Marshal(d.Ownership())
	if err != nil {
		t.Fatal(err)
	}
	want := `{"owner":"` + owner + `","batch":"workers-multicloud","expires_at":"2026-12-02T12:00:00Z","labels":{` +
		`"io.infraweave.lab.batch":"workers-multicloud","io.infraweave.lab.managed-by":"terraform","io.infraweave.lab.owner":"` + owner + `"}}`
	if string(got) != want {
		t.Errorf("ownership %s; want %s", got, want)
	}
}

// The outcome records carry the Python fixture's keys in its order, with an empty
// list for each kind of resource none remains of.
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
		Suite: "policies", Revision: "abc", Passed: true, TerraformVersion: "1.17.2",
		Run: &journal.Run{
			Features: "features", Tags: "@policies", FIPS: true,
			Images: map[string]string{"postgres_image": "p@sha256:00"}, OPA: "v1.0.0",
		},
		Census:  &journal.Census{Scenarios: 3, Steps: 12},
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
  "batch": "policies",
  "revision": "abc",
  "dirty": false,
  "passed": true,
  "terraformVersion": "1.17.2",
  "features": "features",
  "tags": "@policies",
  "partition": "",
  "fips": true,
  "images": {
    "postgres_image": "p@sha256:00"
  },
  "opa": "v1.0.0",
  "scenarios": 3,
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
