package runstate_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// fixture is a run on the fake cloud east: its hosting deployment and
// worker cluster, the fake Terraform that applies them and the store
// that keeps them.
type fixture struct {
	cloud     *fake.Cloud
	terraform *fake.Terraform
	provider  *fake.Provider
	store     runstate.Store
	stages    []stages.Stage
}

func newFixture(t *testing.T, store runstate.Store) *fixture {
	t.Helper()
	// The fake provider fetches a token when a job's token endpoint is
	// set; these tests never reach it.
	t.Setenv(ciidentity.RequestURLVariable, "")
	fc := &fake.Cloud{Directory: t.TempDir()}
	return &fixture{
		cloud: fc, terraform: &fake.Terraform{Cloud: fc}, provider: fake.New("east", fc), store: store,
		stages: []stages.Stage{
			{Role: capabilityprofile.RootHostingDeployment, Root: fake.Root(fake.RootHosting)},
			{Cloud: "east", Role: capabilityprofile.RootWorkerCluster, Root: fake.Root(fake.RootCluster)},
		},
	}
}

// engine is a new engine value over the run directory directory.
func (f *fixture) engine(directory string, j *journal.Journal) *stages.Engine {
	return &stages.Engine{
		Terraform: "terraform", Root: "repository", Directory: directory,
		Processes: command.NewProcesses(f.terraform), Journal: j, Providers: []provider.Provider{f.provider},
		Bounds: capabilityprofile.Bounds{ProvisionSeconds: 600}, Redactor: &evidence.Redactor{}, Store: f.store,
	}
}

// variables are what each fixture root requires.
func variables(st stages.Stage) map[string]any {
	ownership := journal.Ownership{Owner: owner, HostingEnvironment: "east", Labels: map[string]string{journal.OwnerLabel: owner}}
	if st.Role == capabilityprofile.RootHostingDeployment {
		return map[string]any{
			"ownership": ownership, "provider_name": "fake", "domain_name": "zone.example.test",
			"operator_keys": []string{}, "image": "server",
		}
	}
	return map[string]any{
		"ownership": ownership, "cloud": map[string]string{"provider": st.Cloud},
		"cluster_id": "east-cluster", "name": "run-workers", "endpoint": "https://cluster.example.test",
		"ca_certificate": "ca",
	}
}

// apply creates the run in a new directory, applies every stage and
// returns the directory.
func (f *fixture) apply(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	d := &journal.Deployment{
		Owner: owner, HostingEnvironment: "east", Terraform: "terraform", WorkflowRun: "local",
		Parallelism: 1, CleanupSeconds: 600, ExpiresAt: time.Now().Add(time.Hour),
	}
	j, err := stages.Create(t.Context(), directory, d, f.stages, f.store)
	if err != nil {
		t.Fatal(err)
	}
	e := f.engine(directory, j)
	for _, st := range f.stages {
		if _, err := e.Apply(t.Context(), st, variables(st)); err != nil {
			t.Fatal(err)
		}
	}
	return directory
}

// terraformStage is the Terraform stage of st in the run directory of e,
// on the backend e's store gives it.
func terraformStage(t *testing.T, e *stages.Engine, st stages.Stage) *terraform.Stage {
	t.Helper()
	dir := st.Directory(e.Directory)
	backend, err := e.Store.Backend(st.Key(owner), dir)
	if err != nil {
		t.Fatal(err)
	}
	return &terraform.Stage{
		Directory: dir, Root: filepath.Join(e.Root, filepath.FromSlash(st.Root)), Terraform: e.Terraform,
		Runner: e.Processes, Backend: backend, Env: e.Providers[0].Environment(os.Environ()),
	}
}

func TestUnitResumeRebuildsARunDirectoryFromTheStoreAlone(t *testing.T) {
	f := newFixture(t, runstate.Directory(t.TempDir()))
	applied := f.apply(t)
	if err := os.RemoveAll(applied); err != nil {
		t.Fatal(err)
	}

	resumed := filepath.Join(t.TempDir(), "resumed")
	d, err := runstate.Resume(t.Context(), f.store, owner, resumed)
	if err != nil {
		t.Fatal(err)
	}
	if !d.Resumed || d.Owner != owner || d.Clouds["east"].Stages["worker-cluster"] != stages.StatusApplied {
		t.Errorf("resumed journal %+v", d)
	}
	local, err := journal.Read(resumed)
	if err != nil || !local.Resumed {
		t.Errorf("the local journal %+v %v does not say it was resumed", local, err)
	}
	stored, _, err := f.store.Get(t.Context(), runstate.JournalKey(owner))
	if err != nil || bytes.Contains(stored, []byte("resumed")) {
		t.Errorf("the stored journal says it was resumed: %s %v", stored, err)
	}

	e := f.engine(resumed, nil)
	for _, st := range f.stages {
		ts := terraformStage(t, e, st)
		if err := ts.VerifyStateOwner(t.Context(), owner); err != nil {
			t.Errorf("%s: %v", st.Role, err)
		}
		destroyed, err := ts.Destroy(t.Context(), owner, time.Minute)
		if err != nil || destroyed.State != "destroyed" || !destroyed.EmptyState {
			t.Errorf("%s: destroyed %+v %v", st.Role, destroyed, err)
		}
	}
	if left, err := f.cloud.List(); err != nil || len(left) != 0 {
		t.Errorf("the cloud still holds %v %v", left, err)
	}
}

// Resume from the S3 store writes each stage's backend file in place of
// a state, which Terraform reads from the bucket itself.
func TestUnitResumeFromS3WritesEachStagesBackend(t *testing.T) {
	_, url := newS3Fake(t)
	s := openS3(t, url, role)
	f := newFixture(t, s)
	for _, kind := range []string{fake.RootHosting, fake.RootCluster} {
		f.terraform.DeclareBackend(kind, runstate.BackendType)
	}
	applied := f.apply(t)
	if err := os.RemoveAll(applied); err != nil {
		t.Fatal(err)
	}
	resumed := t.TempDir()
	if _, err := runstate.Resume(t.Context(), s, owner, resumed); err != nil {
		t.Fatal(err)
	}
	for _, st := range f.stages {
		dir := st.Directory(resumed)
		for _, file := range []string{runstate.BackendFile, terraform.VariablesFile} {
			if _, err := os.Stat(filepath.Join(dir, file)); err != nil {
				t.Errorf("%s: %v", st.Role, err)
			}
		}
		if _, err := os.Stat(filepath.Join(dir, terraform.StateFile)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s holds a local state on the S3 backend: %v", st.Role, err)
		}
	}
}

func TestUnitResumeOfAnUnknownOwnerIsNoRun(t *testing.T) {
	s := runstate.Directory(t.TempDir())
	directory := filepath.Join(t.TempDir(), "resumed")
	if _, err := runstate.Resume(t.Context(), s, owner, directory); !errors.Is(err, runstate.ErrNoRun) {
		t.Errorf("Resume of an unknown owner = %v, want ErrNoRun", err)
	}
	if _, err := os.Stat(filepath.Join(directory, journal.File)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Resume of an unknown owner wrote a journal: %v", err)
	}
	if _, err := runstate.Resume(t.Context(), s, "not-an-owner", directory); !errors.Is(err, journal.ErrOwner) {
		t.Errorf("Resume of a malformed owner = %v", err)
	}
}

// Resume refuses what would make a teardown skip a stage or adopt a
// directory: a directory with anything in it, a stored journal of another
// owner or that does not decode, and a started stage whose variables or
// state the store lacks.
func TestUnitResumeRefusesAnIncompleteStore(t *testing.T) {
	f := newFixture(t, runstate.Directory(t.TempDir()))
	f.apply(t)
	ctx := t.Context()

	used := t.TempDir()
	if err := os.WriteFile(filepath.Join(used, "earlier"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := runstate.Resume(ctx, f.store, owner, used); !errors.Is(err, runstate.ErrResumeDirectory) {
		t.Errorf("Resume into a used directory = %v", err)
	}
	if _, err := runstate.Resume(ctx, f.store, owner, filepath.Join(used, "earlier")); !errors.Is(err, runstate.ErrResumeDirectory) {
		t.Errorf("Resume into a file = %v", err)
	}

	cluster := f.stages[1].Key(owner)
	for name, c := range map[string]struct {
		key     string
		data    []byte
		rewrite bool
		want    error
	}{
		"variables":       {path.Join(cluster, terraform.VariablesFile), nil, false, runstate.ErrIncomplete},
		"state":           {path.Join(cluster, terraform.StateFile), nil, false, runstate.ErrIncomplete},
		"another owner":   {runstate.JournalKey(owner), nil, true, runstate.ErrJournalOwner},
		"a broken record": {runstate.JournalKey(owner), []byte("{"), false, journal.ErrJournal},
	} {
		t.Run(name, func(t *testing.T) {
			store := runstate.Directory(t.TempDir())
			copyRun(t, f.store, store)
			data := c.data
			if c.rewrite {
				raw, _, _ := store.Get(ctx, c.key)
				data = bytes.ReplaceAll(raw, []byte(owner), []byte(other))
			}
			if data == nil {
				removeKey(t, store, c.key)
			} else if err := store.Put(ctx, c.key, data); err != nil {
				t.Fatal(err)
			}
			directory := t.TempDir()
			if _, err := runstate.Resume(ctx, store, owner, directory); !errors.Is(err, c.want) {
				t.Errorf("Resume = %v, want %v", err, c.want)
			}
			if _, err := os.Stat(filepath.Join(directory, journal.File)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a refused Resume wrote the journal: %v", err)
			}
		})
	}

	// A stage whose apply left no state carries the marker, and resumes
	// as never applied.
	store := runstate.Directory(t.TempDir())
	copyRun(t, f.store, store)
	removeKey(t, store, path.Join(cluster, terraform.StateFile))
	if err := store.Put(ctx, path.Join(cluster, runstate.NoStateObject), nil); err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	if _, err := runstate.Resume(ctx, store, owner, directory); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(f.stages[1].Directory(directory), terraform.StateFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a stage without state resumed with one: %v", err)
	}
}

// copyRun copies owner's run from one directory store to another.
func copyRun(t *testing.T, from, to runstate.Store) {
	t.Helper()
	src, dst := string(from.(runstate.Directory)), string(to.(runstate.Directory))
	if err := os.CopyFS(dst, repofiles.FS(t, src)); err != nil {
		t.Fatal(err)
	}
}

// removeKey removes key's file from a directory store.
func removeKey(t *testing.T, s runstate.Store, key string) {
	t.Helper()
	if err := os.Remove(filepath.Join(string(s.(runstate.Directory)), filepath.FromSlash(key))); err != nil {
		t.Fatal(err)
	}
}

// The runner's services keep no copy in the store, so a journal that
// records them applying or applied still resumes, without their stage.
func TestUnitResumeSkipsTheRunnersServices(t *testing.T) {
	f := newFixture(t, runstate.Directory(t.TempDir()))
	f.apply(t)
	ctx := t.Context()
	for _, status := range []string{stages.StatusApplying, stages.StatusApplied} {
		raw, _, err := f.store.Get(ctx, runstate.JournalKey(owner))
		if err != nil {
			t.Fatal(err)
		}
		d, err := journal.Decode(raw)
		if err != nil {
			t.Fatal(err)
		}
		d.Clouds["east"].Stages[string(capabilityprofile.RootRunnerServices)] = status
		data, err := json.Marshal(d)
		if err != nil {
			t.Fatal(err)
		}
		if err := f.store.Put(ctx, runstate.JournalKey(owner), data); err != nil {
			t.Fatal(err)
		}
		directory := t.TempDir()
		resumed, err := runstate.Resume(ctx, f.store, owner, directory)
		if err != nil {
			t.Fatalf("%s: Resume = %v", status, err)
		}
		if resumed.Clouds["east"].Stages[string(capabilityprofile.RootRunnerServices)] != status {
			t.Errorf("%s: the resumed journal lost the services' status", status)
		}
		if _, err := os.Stat(filepath.Join(directory, string(capabilityprofile.RootRunnerServices))); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s: Resume wrote a services stage: %v", status, err)
		}
	}
}

// A version control provider's stage keeps its state local on the S3
// store too, so Resume restores its state file and writes it no backend.
func TestUnitResumeFromS3RestoresAVersionControlProvidersLocalState(t *testing.T) {
	_, url := newS3Fake(t)
	s := openS3(t, url, role)
	f := newFixture(t, s)
	vcs := stages.Stage{Cloud: "east", Role: capabilityprofile.RootVersionControlProvider, Root: fake.Root(fake.RootCluster)}
	f.stages = []stages.Stage{vcs}
	directory := t.TempDir()
	d := &journal.Deployment{
		Owner: owner, HostingEnvironment: "east", Terraform: "terraform", WorkflowRun: "local",
		Parallelism: 1, CleanupSeconds: 600, ExpiresAt: time.Now().Add(time.Hour),
	}
	j, err := stages.Create(t.Context(), directory, d, f.stages, s)
	if err != nil {
		t.Fatal(err)
	}
	// The fixture cluster root prints no repository output: the apply
	// fails once its state is kept, and the stage stays applying.
	if _, err := f.engine(directory, j).Apply(t.Context(), vcs, variables(stages.Stage{Cloud: "east"})); err == nil {
		t.Fatal("the apply of a root without a repository output passed")
	}
	resumed := t.TempDir()
	if _, err := runstate.Resume(t.Context(), s, owner, resumed); err != nil {
		t.Fatal(err)
	}
	dir := vcs.Directory(resumed)
	if _, err := os.Stat(filepath.Join(dir, terraform.StateFile)); err != nil {
		t.Errorf("the resumed stage holds no local state: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, runstate.BackendFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the resumed stage holds a backend file: %v", err)
	}
}
