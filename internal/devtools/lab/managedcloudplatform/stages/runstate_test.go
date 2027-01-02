package stages

import (
	"bytes"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// stored reads key from the run's store, failing the test when it is
// absent.
func (r *run) stored(t *testing.T, key string) []byte {
	t.Helper()
	data, found, err := r.store.Get(t.Context(), key)
	if err != nil || !found {
		t.Fatalf("the store holds no %s: %v", key, err)
	}
	return data
}

func TestUnitEngineSavesVariablesBeforeInit(t *testing.T) {
	r := newRun(t, "east")
	r.store.trace(r.events)
	st := clusterStage("east")
	if err := r.apply(t.Context(), st); err != nil {
		t.Fatal(err)
	}
	variables := path.Join(st.Key(owner), terraform.VariablesFile)
	got := r.events.all()
	put, init := slices.Index(got, "put "+variables), slices.Index(got, "cluster init")
	if put < 0 || init < 0 || put > init {
		t.Errorf("events %v, want the variables saved before init", got)
	}
	local, err := repofiles.Read(t, filepath.Join(st.Directory(r.engine.Directory), terraform.VariablesFile))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(r.stored(t, variables), local) {
		t.Errorf("the stored variables differ from the stage's")
	}
	state := path.Join(st.Key(owner), terraform.StateFile)
	if !slices.Contains(got, "put "+state) || slices.Index(got, "put "+state) < slices.Index(got, "cluster apply") {
		t.Errorf("events %v, want the local state saved after the apply", got)
	}
}

func TestUnitEngineSavesStateAfterAFailedApply(t *testing.T) {
	r := newRun(t, "east")
	r.terraform.FailApply("cluster")
	st := clusterStage("east")
	if err := r.apply(t.Context(), st); !errors.Is(err, terraform.ErrFailed) {
		t.Fatalf("the failed apply returned %v", err)
	}
	local, err := repofiles.Read(t, filepath.Join(st.Directory(r.engine.Directory), terraform.StateFile))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(r.stored(t, path.Join(st.Key(owner), terraform.StateFile)), local) {
		t.Errorf("the stored state differs from the state the failed apply left")
	}
}

// An apply that leaves no state file, such as one stopped before it
// created anything, is recorded with the no-state marker.
func TestUnitAnApplyWithoutStateLeavesTheMarker(t *testing.T) {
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
			t.Fatalf("the interrupted apply returned %v", err)
		}
	case <-time.After(wait):
		t.Fatal("the interrupted apply did not return")
	}
	key := clusterStage("east").Key(owner)
	r.stored(t, path.Join(key, runstate.NoStateObject))
	if _, found, _ := r.store.Get(t.Context(), path.Join(key, terraform.StateFile)); found {
		t.Error("the store holds a state the apply never wrote")
	}
}

// A stage whose copy cannot be saved stops: before init when the
// variables cannot be saved, and with the apply's own error kept when its
// state cannot.
func TestUnitAFailedSaveFailsTheStage(t *testing.T) {
	r := newRun(t, "east")
	r.store.refuseKeys(terraform.VariablesFile)
	if err := r.apply(t.Context(), clusterStage("east")); !errors.Is(err, errRefused) {
		t.Fatalf("a stage whose variables were not saved returned %v", err)
	}
	if ran := r.terraform.Ran(); len(ran) != 0 {
		t.Errorf("Terraform ran %v without the variables saved", ran)
	}

	r = newRun(t, "east")
	r.store.refuseKeys(terraform.StateFile)
	if _, err := r.engine.Apply(t.Context(), clusterStage("east"), r.variables(clusterStage("east"))); !errors.Is(err, errRefused) {
		t.Fatalf("a stage whose state was not saved returned %v", err)
	}
	if got := r.statuses(t)["east"]["worker-cluster"]; got != StatusApplying {
		t.Errorf("the stage whose state was not saved is %s, want it left applying", got)
	}

	r = newRun(t, "east")
	r.store.refuseKeys(runstate.JournalObject)
	if err := r.apply(t.Context(), clusterStage("east")); !errors.Is(err, errRefused) {
		t.Fatalf("a stage whose journal was not mirrored returned %v", err)
	}
	if got := r.terraform.verb("apply"); len(got) != 0 {
		t.Errorf("Terraform applied %+v with the journal unmirrored", got)
	}
}

func TestUnitJournalIsMirroredBeforeTheFirstApply(t *testing.T) {
	r := newRun(t, "east")
	if ran := r.terraform.Ran(); len(ran) != 0 {
		t.Fatalf("Terraform ran %v before the journal was mirrored", ran)
	}
	d, err := journal.Decode(r.stored(t, runstate.JournalKey(owner)))
	if err != nil {
		t.Fatal(err)
	}
	if d.Owner != owner || d.Clouds["east"].Stages["worker-cluster"] != StatusPending {
		t.Errorf("the mirrored journal %+v", d)
	}
	if err := r.apply(t.Context(), clusterStage("east")); err != nil {
		t.Fatal(err)
	}
	local, err := repofiles.Read(t, filepath.Join(r.engine.Directory, journal.File))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(r.stored(t, runstate.JournalKey(owner)), local) {
		t.Errorf("the mirrored journal differs from the run directory's")
	}

	directory := t.TempDir()
	if _, err := Create(t.Context(), directory, &journal.Deployment{Owner: owner, HostingEnvironment: "east"}, nil, nil); !errors.Is(err, ErrNoStore) {
		t.Errorf("created a run without a store: %v", err)
	}
	if _, err := os.Stat(filepath.Join(directory, journal.File)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a run without a store wrote its journal: %v", err)
	}
	r.engine.Store = nil
	if err := r.apply(t.Context(), clusterStage("east")); !errors.Is(err, ErrNoStore) {
		t.Errorf("applied a stage without a store: %v", err)
	}
}

// A stage's root declares the backend its store hands it: backend "s3"
// for the S3 store's configuration and backend "local" for the directory
// store. Any other root is refused at init, before it plans or creates
// anything.
func TestUnitARunRootMustDeclareTheBackendItsStoreUses(t *testing.T) {
	remote := func(key, _ string) []string { return []string{"key=" + key + "/terraform.tfstate"} }
	for _, tc := range []struct {
		name     string
		backend  func(key, directory string) []string
		declared string
		refused  bool
	}{
		{name: "the directory store and backend local", declared: "local"},
		{name: "the directory store and backend s3", declared: runstate.BackendType, refused: true},
		{name: "the directory store and no backend", declared: "", refused: true},
		{name: "the S3 store and backend s3", backend: remote, declared: runstate.BackendType},
		{name: "the S3 store and backend local", backend: remote, declared: "local", refused: true},
		{name: "the S3 store and no backend", backend: remote, declared: "", refused: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRun(t, "east")
			r.store.backend = tc.backend
			r.terraform.DeclareBackend(fake.RootCluster, tc.declared)
			err := r.apply(t.Context(), clusterStage("east"))
			if !tc.refused {
				if err != nil {
					t.Fatalf("the root that declares its store's backend was refused: %v", err)
				}
				return
			}
			if !errors.Is(err, terraform.ErrBackend) {
				t.Fatalf("Apply = %v, want ErrBackend", err)
			}
			if got := r.terraform.Ran(); !slices.Equal(got, []string{"cluster init"}) {
				t.Errorf("Terraform ran %v, want init alone", got)
			}
			if left, err := r.cloud.List(); err != nil || len(left) != 0 {
				t.Errorf("the refused stage created %v %v", left, err)
			}
		})
	}
}

// A version control provider's stage keeps its state on the local backend
// on every store, its root declaring backend "local", and the store a copy
// of it; StateList and Values read it back, and a stage never applied
// lists nothing.
func TestUnitAVersionControlProviderStageKeepsItsStateLocalOnEveryStore(t *testing.T) {
	r := newRun(t, "east")
	r.store.backend = func(key, _ string) []string { return []string{"key=" + key + "/terraform.tfstate"} }
	st := Stage{Cloud: "east", Role: capabilityprofile.RootVersionControlProvider, Root: fake.Root(fake.RootCluster)}
	if got := st.Output(); got != "repository" {
		t.Errorf("the output of a version control provider's stage = %q", got)
	}
	if listed, err := r.engine.StateList(t.Context(), st); err != nil || listed != nil {
		t.Errorf("the state of a stage never applied = %v, %v", listed, err)
	}
	// The fixture cluster root prints no repository output, so the apply
	// fails once its state is written.
	vars := r.variables(clusterStage("east"))
	if _, err := r.engine.Apply(t.Context(), st, vars); err == nil || !strings.Contains(err.Error(), "repository") {
		t.Fatalf("Apply = %v; want the repository output missing", err)
	}
	local, err := repofiles.Read(t, filepath.Join(st.Directory(r.engine.Directory), terraform.StateFile))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(r.stored(t, path.Join(st.Key(owner), terraform.StateFile)), local) {
		t.Errorf("the store holds no copy of the stage's local state")
	}
	listed, err := r.engine.StateList(t.Context(), st)
	if err != nil || len(listed) != 1 {
		t.Errorf("the stage's state lists %v, %v", listed, err)
	}
	values, err := r.engine.Values(t.Context(), st)
	if err != nil || len(values["cluster"]) == 0 {
		t.Errorf("the stage's outputs %v, %v", values, err)
	}
	r.engine.Store = nil
	if _, err := r.engine.Values(t.Context(), st); !errors.Is(err, ErrNoStore) {
		t.Errorf("outputs without a store read %v", err)
	}
	if _, err := r.engine.StateList(t.Context(), st); !errors.Is(err, ErrNoStore) {
		t.Errorf("a state without a store listed %v", err)
	}
}
