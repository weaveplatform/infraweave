package runstate

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// pending is the status stages.Create journals every stage with: a stage
// still pending never wrote its variables, so a store holds nothing of it.
const pending = "pending"

var (
	// ErrNoRun is returned by Resume for an owner the store keeps no
	// journal for.
	ErrNoRun = errors.New("the run-state store keeps no journal for the owner")
	// ErrResumeDirectory is returned by Resume for a directory that is
	// not new or empty: an existing run directory is never adopted.
	ErrResumeDirectory = errors.New("the directory to resume into is not new or empty")
	// ErrIncomplete is returned by Resume for a stage the journal records
	// as started whose variables the store lacks, or, on the local
	// backend, whose state the store lacks without the no-state marker: a
	// directory without them would read as never applied, and a teardown
	// would skip what the stage may own.
	ErrIncomplete = errors.New("the run-state store lacks a started stage's files")
	// ErrJournalOwner is returned for a stored journal of another owner.
	ErrJournalOwner = errors.New("the stored journal names another owner")
)

// Resume rebuilds owner's run directory from s alone, into directory,
// which must be new or empty: every stage the journal names gets its
// directory, with its variables and, for a stage on the local backend,
// its state, and deployment.json is written last, so a directory holding
// a journal holds every stage it names. The journal returned, and its
// local copy, carry Resumed.
func Resume(ctx context.Context, s Store, owner, directory string) (*journal.Deployment, error) {
	if err := journal.CheckOwner(owner); err != nil {
		return nil, fmt.Errorf("resume: %w", err)
	}
	if err := emptyDirectory(directory); err != nil {
		return nil, err
	}
	raw, found, err := s.Get(ctx, JournalKey(owner))
	if err != nil {
		return nil, fmt.Errorf("resume %s: %w", owner, err)
	}
	if !found {
		return nil, fmt.Errorf("%w: %s", ErrNoRun, owner)
	}
	d, err := journal.Decode(raw)
	if err != nil {
		return nil, fmt.Errorf("resume %s: %w", owner, err)
	}
	if d.Owner != owner {
		return nil, fmt.Errorf("%w: %s holds %s's journal", ErrJournalOwner, JournalKey(owner), d.Owner)
	}
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return nil, fmt.Errorf("resume: %w", err)
	}
	for _, cloud := range slices.Sorted(maps.Keys(d.Clouds)) {
		c := d.Clouds[cloud]
		for _, role := range slices.Sorted(maps.Keys(c.Stages)) {
			// The runner's services keep their state in the run directory on
			// the runner whose Docker runs them, never in the store: a fresh
			// process has nothing of theirs to restore or destroy.
			if capabilityprofile.RootRole(role) == capabilityprofile.RootRunnerServices {
				continue
			}
			if err := restoreStage(ctx, s, owner, directory, stageCloud(cloud, role), role, c.Stages[role]); err != nil {
				return nil, err
			}
		}
	}
	d.Resumed = true
	if err := journal.Write(directory, d); err != nil {
		return nil, fmt.Errorf("resume: %w", err)
	}
	return d, nil
}

// stageCloud is the cloud a stage journalled under cloud was applied
// with: none for a role that belongs to no cloud, which the journal keeps
// under the hosting environment.
func stageCloud(cloud, role string) string {
	switch capabilityprofile.RootRole(role) {
	case capabilityprofile.RootHostingDeployment, capabilityprofile.RootRunnerServices, capabilityprofile.RootRunSources:
		return ""
	}
	return cloud
}

// restoreStage recreates one stage's directory from s.
func restoreStage(ctx context.Context, s Store, owner, directory, cloud, role, status string) error {
	rel := StagePath(cloud, role)
	dir := filepath.Join(directory, filepath.FromSlash(rel))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("resume %s: %w", rel, err)
	}
	key := path.Join(OwnerKey(owner), rel)
	// A role whose state stays local is on the local backend on every
	// store, which keeps a copy of its state.
	var backend []string
	if !capabilityprofile.RootRole(role).LocalBackend() {
		var err error
		if backend, err = s.Backend(key, dir); err != nil {
			return fmt.Errorf("resume %s: %w", rel, err)
		}
	}
	found, err := restoreFile(ctx, s, key, dir, terraform.VariablesFile)
	if err != nil {
		return err
	}
	if !found && status != pending {
		return fmt.Errorf("%w: %s is %s but %s is missing", ErrIncomplete, rel, status, path.Join(key, terraform.VariablesFile))
	}
	if backend != nil || status == pending {
		return nil
	}
	if found, err = restoreFile(ctx, s, key, dir, terraform.StateFile); err != nil || found {
		return err
	}
	// An applying stage on the local backend whose apply left no state
	// file has the marker in its place; without either, the copy never
	// arrived and the stage may own what no state records.
	_, none, err := s.Get(ctx, path.Join(key, NoStateObject))
	if err != nil {
		return fmt.Errorf("resume %s: %w", rel, err)
	}
	if !none {
		return fmt.Errorf("%w: %s is %s but %s is missing", ErrIncomplete, rel, status, path.Join(key, terraform.StateFile))
	}
	return nil
}

// restoreFile writes key/file of s as file in dir, reporting whether s
// holds it.
func restoreFile(ctx context.Context, s Store, key, dir, file string) (bool, error) {
	data, found, err := s.Get(ctx, path.Join(key, file))
	if err == nil && found {
		err = evidence.WritePrivate(filepath.Join(dir, file), data)
	}
	if err != nil {
		return false, fmt.Errorf("resume %s: %w", key, err)
	}
	return found, nil
}

// emptyDirectory refuses a directory that exists with anything in it.
func emptyDirectory(directory string) error {
	f, err := os.Open(directory) //nolint:gosec // the directory the caller names
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("resume: %w", err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Readdirnames(1); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: %s", ErrResumeDirectory, directory)
	}
	return nil
}
