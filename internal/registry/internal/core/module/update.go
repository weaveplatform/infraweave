package module

import (
	"context"
	"errors"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// UpdateInput is a module's replacement: its source and its settings.
// The ID, name and provider a module is created with never change.
// Settings.Space empty puts the module in the account's top space, as
// every other setting an update leaves out takes its create default.
type UpdateInput struct {
	Namespace      string
	Provider       string
	Repository     string
	RepositoryURL  *string
	VCSIntegration *string
	Settings       Settings
}

// Update replaces the source and settings of p's module slug with in's;
// each setting in leaves out takes the value a create gives it. The
// route has decided STACK_UPDATE on the module's space; a move holds the
// target space and decides the same there.
func (s *Service) Update(ctx context.Context, p kernel.Principal, slug string, expect kernel.Expect, in UpdateInput) (port.Module, error) {
	checked, head, err := s.checkUpdate(ctx, p, slug, in)
	if err != nil {
		return port.Module{}, err
	}
	return s.write(ctx, p, audit.ModuleUpdate, slug, expect, func(ctx context.Context, m *port.Module) error {
		space, err := s.space(ctx, p, in.Settings.Space)
		if err != nil {
			return err
		}
		if space != m.Space {
			if err := s.requireUpdate(ctx, p, space); err != nil {
				return err
			}
			if err := s.moving(ctx, *m, space); err != nil {
				return err
			}
			m.Space = space
		}
		before := sourceOf(*m)
		m.Namespace, m.Provider, m.Repository = in.Namespace, in.Provider, in.Repository
		m.RepositoryURL = in.RepositoryURL
		m.Administrative, m.GithubDeploy, m.LocalPreview = false, true, false
		m.Protected, m.SkipVendor, m.WorkflowTool = false, false, DefaultWorkflowTool
		apply(m, in.Settings)
		if err := s.bindPool(ctx, m, in.Settings.WorkerPool, "/workerPool"); err != nil {
			return err
		}
		if err := s.bindIntegration(ctx, m, in.VCSIntegration); err != nil {
			return err
		}
		if sourceOf(*m) != before {
			m.VCSDetached = false
		}
		if m.Branch != before.branch {
			// A source other than the one checked is a write that
			// raced this one, whose branch no one resolved.
			if checked == nil || sourceOf(*m) != *checked {
				return kernel.ErrStale
			}
			m.TrackedCommit = head
		}
		return s.shareAccounts(ctx, p, *m, in.Settings.SharedAccounts, "/sharedAccounts")
	})
}

// checkUpdate resolves the branch in gives p's module slug on the source
// in gives it, before the update's transaction, where in changes the
// module's branch; it answers the source it checked and the branch's
// head, nil when the branch stays as it is. A move or an integration the
// caller may not bind is refused before the provider is called, as the
// update would refuse it.
func (s *Service) checkUpdate(ctx context.Context, p kernel.Principal, slug string, in UpdateInput) (*source, *string, error) {
	m, err := s.store.BySlug(ctx, p.AccountID, slug, port.NoLock)
	if errors.Is(err, port.ErrNotFound) {
		return nil, nil, &Missing{Kind: "module", ID: slug}
	} else if err != nil {
		return nil, nil, err //nolint:wrapcheck // the store names the read
	}
	if in.Settings.Branch == m.Branch {
		return nil, nil, nil
	}
	space, err := s.space(ctx, p, in.Settings.Space)
	if err != nil {
		return nil, nil, err
	}
	if space != m.Space {
		if err := s.requireUpdate(ctx, p, space); err != nil {
			return nil, nil, err
		}
		m.Space = space
	}
	m.Namespace, m.Provider, m.Repository = in.Namespace, in.Provider, in.Repository
	m.RepositoryURL, m.Branch = in.RepositoryURL, in.Settings.Branch
	m.ProjectRoot = in.Settings.ProjectRoot
	if err := s.bindIntegration(ctx, &m, in.VCSIntegration); err != nil {
		return nil, nil, err
	}
	after := sourceOf(m)
	head, err := s.checkBranch(ctx, m, "/branch")
	if err != nil {
		return nil, nil, err
	}
	return &after, head, nil
}

// source is where a module's source lives, which a write that changes
// it rebinds: a detached module is attached again.
type source struct {
	provider, namespace, repository, url, branch string
	integration                                  kernel.ULID
}

func sourceOf(m port.Module) source {
	src := source{provider: m.Provider, namespace: m.Namespace, repository: m.Repository, branch: m.Branch}
	if m.RepositoryURL != nil {
		src.url = *m.RepositoryURL
	}
	if m.VCSIntegration != nil {
		src.integration = *m.VCSIntegration
	}
	return src
}

// requireUpdate refuses p a module's update in space unless it holds
// STACK_UPDATE or STACK_MANAGE there, each of which a Space admin holds.
func (s *Service) requireUpdate(ctx context.Context, p kernel.Principal, space kernel.ULID) error {
	err := s.require(ctx, p, accessapi.ActionStackUpdate, space)
	if _, denied := errors.AsType[*Denied](err); denied {
		return s.require(ctx, p, accessapi.ActionStackManage, space)
	}
	return err
}

// write reads p's account's module slug locked for its transaction, refuses it
// with kernel.ErrStale unless expect accepts its version, lets change
// alter it, writes it with its version raised and records action.
func (s *Service) write(ctx context.Context, p kernel.Principal, action, slug string, expect kernel.Expect, change func(context.Context, *port.Module) error) (port.Module, error) {
	var m port.Module
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		var err error
		if m, err = s.store.BySlug(ctx, p.AccountID, slug, port.Update); errors.Is(err, port.ErrNotFound) {
			return &Missing{Kind: "module", ID: slug}
		} else if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		if err := expect.Check(m.Version); err != nil {
			return err //nolint:wrapcheck // kernel.ErrStale is the answer
		}
		if err := change(ctx, &m); err != nil {
			return err
		}
		m.Version++
		m.UpdatedAt = s.now()
		if err := s.store.Write(ctx, m); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if err := s.changed(ctx, m.Account, m.ID); err != nil {
			return err
		}
		return audit.Change(ctx, p, action, resource(m)) //nolint:wrapcheck // the trail names the write
	})
	return m, err //nolint:wrapcheck // each step in the transaction names itself
}

// SetStar stars p's module slug for p when on is set, and removes p's
// star otherwise. The route has decided STACK_SET_STAR on its space.
func (s *Service) SetStar(ctx context.Context, p kernel.Principal, slug string, on bool) (port.Module, error) {
	m, err := s.store.BySlug(ctx, p.AccountID, slug, port.NoLock)
	if err != nil {
		return port.Module{}, err //nolint:wrapcheck // the store names the read
	}
	//nolint:wrapcheck // each step in the transaction names itself
	return m, tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		if err := s.store.SetStar(ctx, p.AccountID, m.ID, port.ActorOf(p), on); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		//nolint:wrapcheck // the trail names the write
		return audit.Change(ctx, p, audit.StackSetStar, resource(m))
	})
}

// Starred reports whether p has starred m.
func (s *Service) Starred(ctx context.Context, p kernel.Principal, m port.Module) (bool, error) {
	return s.store.Starred(ctx, p.AccountID, m.ID, port.ActorOf(p)) //nolint:wrapcheck // the store names the read
}

// SetDisabled disables p's module slug, so it creates no run, or enables
// it again. The route has decided MODULE_DISABLE or MODULE_ENABLE on its
// space.
func (s *Service) SetDisabled(ctx context.Context, p kernel.Principal, slug string, disabled bool) (port.Module, error) {
	action := audit.ModuleEnable
	if disabled {
		action = audit.ModuleDisable
	}
	return s.write(ctx, p, action, slug, kernel.Expect{}, func(_ context.Context, m *port.Module) error {
		m.Disabled = disabled
		return nil
	})
}

// Publish makes p's module slug readable by anyone, with no credential
// included, and answers it; a published module is answered as it is. No
// operation clears the mark. The route has decided MODULE_PUBLISH on its
// space.
//
// ref: decision 0014 § "Sharing"; capture C368
func (s *Service) Publish(ctx context.Context, p kernel.Principal, slug string) (port.Module, error) {
	return s.write(ctx, p, audit.ModulePublish, slug, kernel.Expect{}, func(_ context.Context, m *port.Module) error {
		m.Public = true
		return nil
	})
}
