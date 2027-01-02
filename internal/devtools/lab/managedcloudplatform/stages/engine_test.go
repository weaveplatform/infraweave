package stages

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

func TestUnitStageKeysFollowTheRunStateLayout(t *testing.T) {
	run := filepath.Join("out", "run")
	for _, c := range []struct {
		stage          Stage
		directory, key string
		output         string
	}{
		{Stage{Role: capabilityprofile.RootHostingDeployment}, "hosting", "runs/" + owner + "/hosting", "platform"},
		{Stage{Role: capabilityprofile.RootRunSources}, "run-sources", "runs/" + owner + "/run-sources", "sources"},
		{Stage{Cloud: "east", Role: capabilityprofile.RootWorkerCluster}, "east/cluster", "runs/" + owner + "/east/cluster", "cluster"},
		{Stage{Cloud: "east", Role: capabilityprofile.RootWorkerPoolDeployment}, "east/pool-deployment", "runs/" + owner + "/east/pool-deployment", "hosting"},
		{Stage{Role: capabilityprofile.RootRunnerServices}, "runner-services", "runs/" + owner + "/runner-services", ""},
		{Stage{Cloud: "east", Role: "later-role"}, "east/later-role", "runs/" + owner + "/east/later-role", ""},
	} {
		if got, want := c.stage.Directory(run), filepath.Join(run, filepath.FromSlash(c.directory)); got != want {
			t.Errorf("%+v directory %q, want %q", c.stage, got, want)
		}
		if got := c.stage.Key(owner); got != c.key {
			t.Errorf("%+v key %q, want %q", c.stage, got, c.key)
		}
		if got := c.stage.Output(); got != c.output {
			t.Errorf("%+v output %q, want %q", c.stage, got, c.output)
		}
	}
}

func TestUnitCreateNeverAdoptsAnExistingDirectory(t *testing.T) {
	directory := t.TempDir()
	earlier := []byte(`{"owner":"iw-lab-another-invocation","kind":"managed-cloud-platform"}` + "\n")
	if err := os.WriteFile(filepath.Join(directory, journal.File), earlier, 0o600); err != nil {
		t.Fatal(err)
	}
	d := &journal.Deployment{Owner: owner, HostingEnvironment: "east"}
	if _, err := Create(t.Context(), directory, d, []Stage{hostingStage()}, runstate.Directory(t.TempDir())); !errors.Is(err, ErrAdopt) {
		t.Fatalf("adopted an existing run directory: %v", err)
	}
	if raw, err := repofiles.Read(t, filepath.Join(directory, journal.File)); err != nil || string(raw) != string(earlier) {
		t.Errorf("the earlier journal changed: %q %v", raw, err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 1 {
		t.Errorf("the run directory holds %v %v, want only the earlier journal", entries, err)
	}
}

func TestUnitCreateJournalsEveryStagePendingUnderItsCloud(t *testing.T) {
	directory := t.TempDir()
	expires := time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)
	d := &journal.Deployment{
		Owner: owner, HostingEnvironment: "east", Terraform: "terraform", DefinitionSHA256: "digest",
		Parallelism: 2, CleanupSeconds: 600, ExpiresAt: expires, WorkflowRun: "42",
		Clouds: map[string]*journal.Cloud{"west": {Identifiers: map[string]string{"account": "west-account"}}},
	}
	stages := []Stage{hostingStage(), clusterStage("east"), clusterStage("west")}
	if _, err := Create(t.Context(), directory, d, stages, runstate.Directory(t.TempDir())); err != nil {
		t.Fatal(err)
	}
	got, err := journal.Read(directory)
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != journal.KindManagedCloudPlatform || got.Schema != journal.Schema || got.Owner != owner ||
		got.WorkflowRun != "42" || got.Parallelism != 2 || got.CleanupSeconds != 600 ||
		got.DefinitionSHA256 != "digest" || !got.ExpiresAt.Equal(expires.Truncate(time.Second)) {
		t.Errorf("journal %+v", got)
	}
	want := map[string]map[string]string{
		"east": {"hosting-deployment": StatusPending, "worker-cluster": StatusPending},
		"west": {"worker-cluster": StatusPending},
	}
	for cloud, stages := range want {
		if c := got.Clouds[cloud]; c == nil || !equal(c.Stages, stages) {
			t.Errorf("%s stages %+v, want %v", cloud, c, stages)
		}
	}
	if got.Clouds["west"].Identifiers["account"] != "west-account" {
		t.Errorf("west lost its identifiers: %v", got.Clouds["west"].Identifiers)
	}
}

func TestUnitCreateRefusesAJournalWithoutAnOwner(t *testing.T) {
	if _, err := Create(t.Context(), t.TempDir(), &journal.Deployment{HostingEnvironment: "east"}, nil, runstate.Directory(t.TempDir())); !errors.Is(err, journal.ErrOwner) {
		t.Errorf("created a journal without an owner: %v", err)
	}
}

func equal(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

func TestUnitApplyJournalsApplyingBeforeTerraformApplies(t *testing.T) {
	r := newRun(t, "east")
	r.terraform.journal = r.engine.Directory
	out, err := r.engine.Apply(t.Context(), clusterStage("east"), r.variables(clusterStage("east")))
	if err != nil {
		t.Fatal(err)
	}
	for verb, want := range map[string]string{"init": StatusPending, "plan": StatusPending, "apply": StatusApplying, "output": StatusApplied} {
		got := r.terraform.verb(verb)
		if len(got) != 1 || got[0].status != want {
			t.Errorf("when %s started the journal said %+v, want %s", verb, got, want)
		}
	}
	var cluster struct {
		Owner string `json:"owner"`
	}
	if err := json.Unmarshal(out, &cluster); err != nil || cluster.Owner != owner {
		t.Errorf("output %s: %v", out, err)
	}
	if got := r.statuses(t)["east"]["worker-cluster"]; got != StatusApplied {
		t.Errorf("the applied stage is %s", got)
	}
}

func TestUnitApplyLeavesAFailedStageApplying(t *testing.T) {
	r := newRun(t, "east", "west")
	r.terraform.FailApply("cluster")
	if err := r.apply(t.Context(), clusterStage("west")); !errors.Is(err, terraform.ErrFailed) {
		t.Fatalf("the failed apply returned %v", err)
	}
	st := r.statuses(t)
	if st["west"]["worker-cluster"] != StatusApplying || st["east"]["worker-cluster"] != StatusPending {
		t.Errorf("stages after a failed apply: %v", st)
	}
}

func TestUnitApplyStartsNoApplyItCannotJournal(t *testing.T) {
	r := newRun(t, "east")
	// A directory where the journal was refuses the rename that replaces
	// the journal, on every OS.
	path := filepath.Join(r.engine.Directory, journal.File)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "held"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := r.apply(t.Context(), clusterStage("east")); err == nil {
		t.Fatal("applied a stage the journal could not record")
	}
	if got := r.terraform.verb("apply"); len(got) != 0 {
		t.Errorf("Terraform applied %+v", got)
	}
}

func TestUnitAFailedApplyNamesTerraformsErrorAndTheStage(t *testing.T) {
	r := newRun(t, "east", "west")
	r.terraform.FailApply("cluster")
	err := r.apply(t.Context(), clusterStage("west"))
	if !errors.Is(err, terraform.ErrFailed) {
		t.Fatalf("the failed apply returned %v", err)
	}
	if !strings.Contains(err.Error(), "west worker-cluster: Terraform apply failed in west west worker-cluster: local-exec provisioner error") {
		t.Errorf("the error names neither the stage nor Terraform's error: %v", err)
	}
	printed := r.progress.String()
	for _, line := range []string{
		"west     west worker-cluster: apply (bound 20m00s)",
		"west     west worker-cluster apply failed after ",
		"::group::west west worker-cluster apply: Terraform log excerpt",
	} {
		if !strings.Contains(printed, line) {
			t.Errorf("progress lacks %q:\n%s", line, printed)
		}
	}
}

func TestUnitApplyRefusesARoleWithoutAnOutput(t *testing.T) {
	r := newRun(t, "east")
	if err := r.apply(t.Context(), Stage{Role: capabilityprofile.RootRunnerServices}); !errors.Is(err, ErrNoOutput) {
		t.Errorf("applied a stage without an output: %v", err)
	}
	if ran := r.terraform.Ran(); len(ran) != 0 {
		t.Errorf("Terraform ran %v", ran)
	}
}

func TestUnitALongApplyReportsWhatItIsDoing(t *testing.T) {
	r := newRun(t, "east")
	r.engine.heartbeat = 5 * time.Millisecond
	release := r.terraform.BlockApply("cluster")
	defer release()
	done := make(chan error, 1)
	go func() { done <- r.apply(t.Context(), clusterStage("east")) }()
	r.nextApply(t)
	log := filepath.Join(clusterStage("east").Directory(r.engine.Directory), terraform.LogFile)
	f, err := os.OpenFile(log, os.O_WRONLY|os.O_APPEND, 0o600) //nolint:gosec // the test's own stage log
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("module.workers.helm_release.workers: Still creating... [10s elapsed]\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}
	r.progress.waitFor(t, "(module.workers.helm_release.workers: still creating)")
	release()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.progress.String(), "east     east worker-cluster apply still running after ") {
		t.Errorf("no heartbeat names the apply:\n%s", r.progress.String())
	}
}

func TestUnitApplyBoundsTerraformByProvisionSeconds(t *testing.T) {
	r := newRun(t, "east")
	r.engine.Bounds.ProvisionSeconds = 1234
	if err := r.apply(t.Context(), clusterStage("east")); err != nil {
		t.Fatal(err)
	}
	if got := r.terraform.verb("apply"); len(got) != 1 || got[0].spec.Bound != 1234*time.Second {
		t.Errorf("apply bound %+v, want 1234s", got)
	}
	if got := r.terraform.verb("plan"); len(got) != 1 || got[0].spec.Bound != terraform.Timeout {
		t.Errorf("plan bound %+v, want terraform.Timeout", got)
	}
}

func TestUnitApplyRefreshesCredentialsFirst(t *testing.T) {
	r := newRun(t, "east", "west")
	if err := r.apply(t.Context(), clusterStage("west")); err != nil {
		t.Fatal(err)
	}
	if got := r.events.all(); len(got) < 3 || !slices.Equal(got[:3], []string{"refresh east", "refresh west", "cluster init"}) {
		t.Errorf("events %v, want both refreshes before init", got)
	}

	r = newRun(t, "east", "west")
	r.providers["west"].Unavailable("Refresh")
	if err := r.apply(t.Context(), clusterStage("west")); err == nil || !strings.Contains(err.Error(), "refresh west credentials") {
		t.Errorf("applied with credentials that did not renew: %v", err)
	}
	if ran := r.terraform.Ran(); len(ran) != 0 {
		t.Errorf("Terraform ran %v after a failed refresh", ran)
	}
	if got := r.statuses(t)["west"]["worker-cluster"]; got != StatusPending {
		t.Errorf("the stage is %s", got)
	}
}

func TestUnitApplyHandsTerraformEveryProvidersEnvironmentAndTheBackend(t *testing.T) {
	r := newRun(t, "east")
	r.store.backend = func(key, _ string) []string { return []string{"key=" + key + "/terraform.tfstate"} }
	r.terraform.DeclareBackend(fake.RootCluster, runstate.BackendType)
	if err := r.apply(t.Context(), clusterStage("east")); err != nil {
		t.Fatal(err)
	}
	inits := r.terraform.verb("init")
	if len(inits) != 1 || !slices.Contains(inits[0].spec.Args, "-backend-config=key=runs/"+owner+"/east/cluster/terraform.tfstate") {
		t.Fatalf("init %+v", inits)
	}
	if !slices.ContainsFunc(inits[0].spec.Env, func(kv string) bool { return strings.HasPrefix(kv, "TF_VAR_fake_cloud_directories=") }) {
		t.Errorf("Terraform started without the provider's environment")
	}
}

func TestUnitInterruptStopsOwnedTerraformAndRefusesNewCommands(t *testing.T) {
	r := newRun(t, "east")
	release := r.terraform.BlockApply("cluster")
	defer release()
	done := make(chan error, 1)
	go func() { done <- r.apply(t.Context(), clusterStage("east")) }()
	r.nextApply(t)
	if err := r.engine.Interrupt(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if !errors.Is(err, terraform.ErrFailed) {
			t.Errorf("the interrupted apply returned %v, want a failed apply", err)
		}
	case <-time.After(wait):
		t.Fatal("Interrupt left the apply running")
	}
	if left, err := r.cloud.List(); err != nil || len(left) != 0 {
		t.Errorf("the stopped apply created %v %v", left, err)
	}
	if err := r.apply(t.Context(), hostingStage()); !errors.Is(err, command.ErrInterrupted) {
		t.Errorf("a command started after Interrupt: %v", err)
	}
	if got := r.statuses(t)["east"]["worker-cluster"]; got != StatusApplying {
		t.Errorf("the interrupted stage is %s", got)
	}
}

func TestUnitACancelledRunLeavesEveryStartedStageDestroyable(t *testing.T) {
	r := newRun(t, "east", "west", "north")
	if err := r.apply(t.Context(), hostingStage()); err != nil {
		t.Fatal(err)
	}
	r.nextApply(t)
	release := r.terraform.BlockApply("cluster")
	defer release()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- Each(ctx, 2, []string{"east", "west", "north"}, func(ctx context.Context, cloud string) error {
			return r.apply(ctx, clusterStage(cloud))
		})
	}()
	applying := []string{r.nextApply(t), r.nextApply(t)}
	slices.Sort(applying)
	if !slices.Equal(applying, []string{"east worker-cluster apply", "west worker-cluster apply"}) {
		t.Fatalf("applies in flight %v", applying)
	}
	cancel()
	if err := r.engine.Interrupt(); err != nil {
		t.Fatal(err)
	}
	var err error
	select {
	case err = <-done:
	case <-time.After(wait):
		t.Fatal("Each did not return after the cancellation")
	}
	for _, want := range []string{"east: ", "west: ", "north: not started: context canceled"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Each returned %v, want it to name %q", err, want)
		}
	}
	want := map[string]map[string]string{
		"east":  {"hosting-deployment": StatusApplied, "worker-cluster": StatusApplying},
		"west":  {"worker-cluster": StatusApplying},
		"north": {"worker-cluster": StatusPending},
	}
	got := r.statuses(t)
	for cloud, stages := range want {
		if !equal(got[cloud], stages) {
			t.Errorf("%s stages %v, want %v", cloud, got[cloud], stages)
		}
	}

	// A teardown in the same process takes a fresh Processes, since the
	// interrupted one refuses every command, and destroys every stage the
	// journal names as not pending.
	teardown := *r.engine
	teardown.Processes = command.NewProcesses(r.terraform)
	destroyed := map[string]string{}
	for _, st := range r.stages {
		cloud := teardown.cloud(st)
		if got[cloud][string(st.Role)] == StatusPending {
			continue
		}
		ts, err := teardown.stage(st)
		if err != nil {
			t.Fatal(err)
		}
		d, err := ts.Destroy(t.Context(), owner, time.Minute)
		if err != nil {
			t.Fatalf("destroy %s: %v", teardown.name(st), err)
		}
		destroyed[teardown.name(st)] = d.State
	}
	if !equal(destroyed, map[string]string{
		"east hosting-deployment": "destroyed", "east worker-cluster": "never-applied", "west worker-cluster": "never-applied",
	}) {
		t.Errorf("destroyed %v", destroyed)
	}
	if left, err := r.cloud.List(); err != nil || len(left) != 0 {
		t.Errorf("the cloud still holds %v %v", left, err)
	}
}

func TestUnitInventoryRefusesAnotherOwnersEntry(t *testing.T) {
	r := newRun(t, "east")
	out, err := r.engine.Apply(t.Context(), clusterStage("east"), r.variables(clusterStage("east")))
	if err != nil {
		t.Fatal(err)
	}
	var cluster struct {
		Inventory json.RawMessage `json:"inventory"`
	}
	if err := json.Unmarshal(out, &cluster); err != nil {
		t.Fatal(err)
	}
	entries, raw, err := r.engine.Inventory(cluster.Inventory)
	if err != nil || len(entries) != 1 || len(raw) != 1 || entries[0].Owner != owner || entries[0].Lifecycle != "cluster" {
		t.Fatalf("inventory %+v %s: %v", entries, raw, err)
	}
	entry := func(fields string) json.RawMessage {
		return json.RawMessage(`[{"kind":"cluster","id":"c","scope":"region",` + fields + `}]`)
	}
	for name, inventory := range map[string]json.RawMessage{
		"another owner":     entry(`"owned":true,"owner":"iw-lab-another","lifecycle":"cluster"`),
		"unknown lifecycle": entry(`"owned":true,"owner":"` + owner + `","lifecycle":"forever"`),
		"extra key":         entry(`"owned":true,"owner":"` + owner + `","lifecycle":"cluster","region":"x"`),
		"missing key":       entry(`"owned":true,"lifecycle":"cluster","region":"x"`),
		"fewer keys":        entry(`"owned":true,"lifecycle":"cluster"`),
		"owned not a bool":  entry(`"owned":"yes","owner":"` + owner + `","lifecycle":"cluster"`),
		"not an object":     json.RawMessage(`["cluster"]`),
		"not a list":        json.RawMessage(`{"kind":"cluster"}`),
		"null":              json.RawMessage(`null`),
		"empty id":          json.RawMessage(`[{"kind":"cluster","id":"","scope":"r","owned":false,"owner":"","lifecycle":"external"}]`),
	} {
		if _, _, err := r.engine.Inventory(inventory); !errors.Is(err, ErrInventory) {
			t.Errorf("%s: accepted %s: %v", name, inventory, err)
		}
	}
	external := json.RawMessage(`[{"kind":"zone","id":"z","scope":"global","owned":false,"owner":"iw-lab-another","lifecycle":"external"}]`)
	if entries, _, err := r.engine.Inventory(external); err != nil || len(entries) != 1 || entries[0].Owned {
		t.Errorf("refused a resource the run does not own: %+v %v", entries, err)
	}
}

// Outputs reads every output of an applied stage, and names the stage
// when it cannot.
func TestUnitOutputsReadsEveryOutputOfAnAppliedStage(t *testing.T) {
	r := newRun(t, "east")
	st := hostingStage()
	if err := r.apply(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	values, err := r.engine.Outputs(t.Context(), st)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"platform", "inventory"} {
		if len(values[name]) == 0 {
			t.Errorf("the outputs %v lack %s", values, name)
		}
	}
	if err := r.engine.Interrupt(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.engine.Outputs(t.Context(), st); !errors.Is(err, command.ErrInterrupted) || !strings.Contains(err.Error(), "east hosting-deployment") {
		t.Errorf("the outputs of an interrupted engine read %v", err)
	}
	r.engine.Store = nil
	if _, err := r.engine.Outputs(t.Context(), st); !errors.Is(err, ErrNoStore) {
		t.Errorf("outputs without a store read %v", err)
	}
}

// Output reads another output of an applied stage from its state, and
// names the stage when the output is missing.
func TestUnitOutputReadsAnotherOutputOfAnAppliedStage(t *testing.T) {
	r := newRun(t, "east")
	st := hostingStage()
	if err := r.apply(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	raw, err := r.engine.Output(t.Context(), st, "inventory")
	if err != nil {
		t.Fatal(err)
	}
	if entries, _, err := r.engine.Inventory(raw); err != nil || len(entries) != 1 || entries[0].ID != "platform/"+owner {
		t.Errorf("the hosting stage's inventory %s: %v %v", raw, entries, err)
	}
	if _, err := r.engine.Output(t.Context(), st, "missing"); err == nil || !strings.Contains(err.Error(), "east hosting-deployment") {
		t.Errorf("a missing output read %v", err)
	}
	r.engine.Store = nil
	if _, err := r.engine.Output(t.Context(), st, "inventory"); !errors.Is(err, ErrNoStore) {
		t.Errorf("an output without a store read %v", err)
	}
}
