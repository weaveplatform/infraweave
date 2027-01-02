package contexts

import (
	"context"
	"errors"
	"maps"
	"slices"

	configapi "github.com/weaveplatform/infraweave/internal/configuration/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

var _ configapi.ModuleChanges = (*Service)(nil)

// autoattachModules brings c's automatic attachments to modules in line
// with its labels and space, as autoattach does for stacks, in c's
// transaction under LockAutoattach. An attachment made by hand stays.
func (s *Service) autoattachModules(ctx context.Context, c Context) error {
	if s.modules == nil {
		return nil
	}
	want := map[kernel.ULID]bool{}
	names, all := autoLabels(c.Labels)
	if all || len(names) > 0 {
		tree, err := s.spaces.Tree(ctx, c.Account)
		if err != nil {
			return err //nolint:wrapcheck // the access domain names the read
		}
		modules, err := s.modules.Labelled(ctx, c.Account, Reached(index(tree), c.Space))
		if err != nil {
			return err //nolint:wrapcheck // the registry names the read
		}
		for _, m := range modules {
			if all || slices.ContainsFunc(m.Labels, func(l string) bool { return slices.Contains(names, l) }) {
				want[m.ID] = true
			}
		}
	}
	have, err := s.modules.ContextAttachments(ctx, c.Account, c.ID)
	if err != nil {
		return err //nolint:wrapcheck // the registry names the read
	}
	for _, a := range have {
		if a.Auto && !want[a.Module] {
			if _, _, err := s.modules.DetachContext(ctx, c.Account, a.ID); err != nil {
				return err //nolint:wrapcheck // the registry names the write
			}
		}
		delete(want, a.Module)
	}
	for _, module := range slices.SortedFunc(maps.Keys(want), byID) {
		if err := s.autoAttachModule(ctx, c, module); err != nil {
			return err
		}
	}
	return nil
}

// moduleHandAttachments counts c's attachments to modules made by hand,
// which hold c from an unforced delete; those an autoattach label made do
// not.
func (s *Service) moduleHandAttachments(ctx context.Context, c Context) (int, error) {
	if s.modules == nil {
		return 0, nil
	}
	all, err := s.modules.ContextAttachments(ctx, c.Account, c.ID)
	if err != nil {
		return 0, err //nolint:wrapcheck // the registry names the read
	}
	n := 0
	for _, a := range all {
		if !a.Auto {
			n++
		}
	}
	return n, nil
}

// autoAttachModule attaches c to module automatically.
func (s *Service) autoAttachModule(ctx context.Context, c Context, module kernel.ULID) error {
	return s.modules.AttachContext(ctx, configapi.ModuleContextAttachment{ //nolint:wrapcheck // the registry names the write
		Account: c.Account, ID: kernel.NewULID(), Module: module, Context: c.ID, Auto: true,
		CreatedAt: s.now(),
	})
}

// ModuleChanged brings the automatic attachments of acct's module id in
// line with its labels and space: it attaches each context in the
// module's reach whose autoattach labels name it and detaches each that
// no longer does, each a change of that context. A deleted module has
// none left to match. It joins the registry's transaction, so the
// attachments match the module when the module's write commits.
func (s *Service) ModuleChanged(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error {
	if s.modules == nil {
		return nil
	}
	//nolint:wrapcheck // each step in the transaction names itself
	return tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		if err := s.store.LockAutoattach(ctx, acct); err != nil {
			return err //nolint:wrapcheck // the store names the lock
		}
		m, err := s.modules.TargetByID(ctx, acct, id)
		if errors.Is(err, configapi.ErrNoModule) {
			return nil
		} else if err != nil {
			return err //nolint:wrapcheck // the registry names the read
		}
		tree, err := s.spaces.Tree(ctx, acct)
		if err != nil {
			return err //nolint:wrapcheck // the access domain names the read
		}
		names := []string{Autoattach + AnyStack}
		for _, l := range m.Labels {
			names = append(names, Autoattach+l)
		}
		matched, err := s.store.Labelled(ctx, acct, Reach(index(tree), m.Space), names)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		have, err := s.modules.ModuleContexts(ctx, acct, id)
		if err != nil {
			return err //nolint:wrapcheck // the registry names the read
		}
		attached := map[kernel.ULID]configapi.ModuleContextAttachment{}
		for _, a := range have {
			attached[a.Context] = a
		}
		on := &Attachment{Module: id}
		for _, c := range matched {
			if _, ok := attached[c.ID]; ok {
				delete(attached, c.ID)
				continue
			}
			if err := s.restack(ctx, c, configapi.ChangeAttached, on,
				func(ctx context.Context, c Context) (bool, error) {
					return true, s.autoAttachModule(ctx, c, id)
				}); err != nil {
				return err
			}
		}
		for _, a := range attached {
			if !a.Auto {
				continue
			}
			c, err := s.store.ByIDs(ctx, acct, []kernel.ULID{a.Context})
			if err != nil {
				return err //nolint:wrapcheck // the store names the read
			}
			if err := s.restack(ctx, c[a.Context], configapi.ChangeDetached, on,
				func(ctx context.Context, _ Context) (bool, error) {
					_, ok, err := s.modules.DetachContext(ctx, acct, a.ID)
					return ok, err //nolint:wrapcheck // the registry names the write
				}); err != nil {
				return err
			}
		}
		return nil
	})
}
