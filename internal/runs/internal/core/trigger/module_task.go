package trigger

import (
	"context"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// BindModuleOwners binds the registry's reads of the module a task names
// by its ID, the back edge internal/app binds once that domain is
// constructed. Until then a task's ID names stacks alone.
func (s *Service) BindModuleOwners(m runsapi.ModuleOwners) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.modules = m
}

// moduleOwners is the bound runsapi.ModuleOwners, nil while none is.
func (s *Service) moduleOwners() runsapi.ModuleOwners {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.modules
}

// taskOnModule creates p's TASK run of t on its account's module slug,
// when no stack has that ID: a stack and a module share their IDs, so at
// most one of them answers. The run works on the commit the module
// tracks, on its branch. No TASK policy is evaluated, since none can be
// attached to a module. err is the stack's read, which answers when
// nothing reads modules.
func (s *Service) taskOnModule(ctx context.Context, p kernel.Principal, slug string, t kernel.Task, err error) (read.View, error) {
	owners := s.moduleOwners()
	if owners == nil {
		return read.View{}, err
	}
	ref, err := owners.BySlug(ctx, p.AccountID, slug)
	if err != nil {
		return read.View{}, err //nolint:wrapcheck // the registry names the read
	}
	// Request reads the tracked commit's details from the module's
	// repository, so it runs before the transaction, which holds no row
	// while a provider answers.
	m, elements, err := owners.Request(ctx, p.AccountID, ref.ID)
	if err != nil {
		return read.View{}, err //nolint:wrapcheck // as above
	}
	commit := m.TrackedCommit
	commit.Branch = m.Branch
	by := p.Login
	if by == "" {
		by = p.Caller()
	}
	var v read.View
	err = tx.Do(ctx, s.d.DB, tx.Options{}, func(ctx context.Context) error {
		created, err := s.Create(ctx, runsapi.CreateRequest{
			Account: p.AccountID, Type: kernel.RunTypeTask, Commit: commit, TriggeredBy: by,
			Mode: runsapi.None, Task: &t, Module: &m, ConfigElements: elements,
		})
		if err != nil {
			return err
		}
		run := lifecycle.Run{ID: created.ID, Module: &m}
		if err := lifecycle.Audit(ctx, p, audit.TaskCreate, run, stacksapi.Stack{ID: m.ID, Slug: slug}); err != nil {
			return err //nolint:wrapcheck // the trail names the write
		}
		views, err := s.d.Views.ModuleRuns(ctx, p, m.ID, []kernel.ULID{created.ID})
		if err != nil {
			return err //nolint:wrapcheck // the read names itself
		}
		v = views[0]
		return nil
	})
	if err != nil {
		return read.View{}, fmt.Errorf("runs: task on module %s: %w", slug, err)
	}
	return v, nil
}

// noStack reports whether err is a stack's read finding none.
func noStack(err error) bool { return errors.Is(err, stacksapi.ErrNotFound) }
