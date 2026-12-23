package version

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/iac/modulemetadata"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// parses reports whether m's versions are parsed by a PARSE run, on a
// worker in m's runner image, rather than by the archive job.
//
// ref: capture C360
func parses(m port.Module) bool { return m.RunnerImage != nil && *m.RunnerImage != "" }

// parsed reports whether v's metadata is in: always for a version the
// archive job describes, and once its PARSE run has recorded it for one
// a PARSE run describes.
func parsed(v Version) bool { return v.ParseRun == nil || v.Metadata != nil }

// startParse creates, in the context's transaction, the PARSE run of v,
// a version of m, when m names a runner image, and names it on v: a run
// of the module at v's commit, titled by the commit's message, which
// runs no command.
//
// ref: Spacelift as observed, 2026-12-19: versionCreate on a module with runnerImage set creates a PARSE run, title the commit message, triggered by the caller, no command
func (s *Service) startParse(ctx context.Context, m port.Module, v *Version) error {
	if !parses(m) {
		return nil
	}
	d, err := s.testRunDeps()
	if err != nil {
		return err
	}
	mod := runModule(m)
	created, err := d.Creator.Create(ctx, runsapi.CreateRequest{
		Account: v.Account, Type: kernel.RunTypeParse, Mode: runsapi.None, TriggeredBy: runTriggeredBy(*v),
		Commit: runCommit(m, *v), Module: &mod,
	})
	if err != nil {
		return fmt.Errorf("registry: create the PARSE run of module %s: %w", m.ID, err)
	}
	v.ParseRun = &created.ID
	return nil
}

// ParseEnded hears how a version's PARSE run ended, in the transaction
// that ends the run: a run that FINISHED records its metadata on its
// version and, once the version's archive is built and every test case
// passed, makes it ACTIVE; one that did not makes it FAILED with no
// metadata, leaving its test runs to end on their own. An ending no
// PENDING version names, or one heard before, changes nothing.
//
// ref: decision 0014 § "Module versions"
// ref: capture C361
func (s *Service) ParseEnded(ctx context.Context, e runsapi.ParseEnded) error {
	v, err := s.store.LockParsedVersion(ctx, e.Account, e.Module, e.Run)
	if errors.Is(err, ErrNotFound) {
		return nil
	} else if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	if v.State != StatePending || v.Metadata != nil {
		return nil
	}
	if e.State != kernel.RunStateFinished {
		return s.store.SetParseFailed(ctx, v.Account, v.Module, v.ID) //nolint:wrapcheck // the store names the write
	}
	var md modulemetadata.Metadata
	if err := json.Unmarshal(e.Metadata, &md); err != nil {
		return fmt.Errorf("registry: read the metadata of version %s: %w", v.ID, err)
	}
	if err := s.store.SetMetadata(ctx, v.Account, v.Module, v.ID, md); err != nil {
		return err //nolint:wrapcheck // the store names the write
	}
	v.Metadata = &md
	if v.ArchiveKey == "" {
		return nil
	}
	return s.settle(ctx, v)
}

// settle makes v, a PENDING version whose archive is built and whose
// metadata is in, ACTIVE once every one of its test cases passed.
func (s *Service) settle(ctx context.Context, v Version) error {
	if v.TestCount > 0 {
		runs, err := s.store.TestRuns(ctx, v.Account, v.Module, v.ID)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		passed := 0
		for _, t := range runs {
			if t.Passed != nil && *t.Passed {
				passed++
			}
		}
		if passed < v.TestCount {
			return nil
		}
	}
	return s.store.SetVersionState(ctx, v.Account, v.Module, v.ID, StateActive) //nolint:wrapcheck // the store names the write
}
