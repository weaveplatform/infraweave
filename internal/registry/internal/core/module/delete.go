package module

import (
	"context"
	"errors"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// Delete deletes p's module slug, when expect accepts its version, and
// answers it as it was. A public module is refused before any other
// check, and so is a module protected from deletion, as a stack is; its versions do not hold it, and go with it, each with its
// archive and its test runs, and so do its runs once each has ended. A
// module one of whose runs is under way is refused with
// runsapi.ErrModuleRunsActive and nothing is deleted.
//
// ref: decision 0014 § "Storage"; Spacelift as observed, 2026-12-19
func (s *Service) Delete(ctx context.Context, p kernel.Principal, slug string, expect kernel.Expect) (port.Module, error) {
	var m port.Module
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		var err error
		if m, err = s.store.BySlug(ctx, p.AccountID, slug, port.Update); errors.Is(err, port.ErrNotFound) {
			return &Missing{Kind: "module", ID: slug}
		} else if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		if m.Public {
			return ErrPublic
		}
		if err := expect.Check(m.Version); err != nil {
			return err //nolint:wrapcheck // kernel.ErrStale is the answer
		}
		if m.Protected {
			return &kernel.Invalid{Detail: "The module is protected from deletion; " +
				"turn protectFromDeletion off first."}
		}
		if s.runs != nil {
			if err := s.runs.Deleting(ctx, m.Account, m.ID); err != nil {
				return err //nolint:wrapcheck // runsapi.ErrModuleRunsActive is the answer
			}
		}
		if s.versions != nil {
			if err := s.versions.DeleteArchives(ctx, m.Account, m.ID); err != nil {
				return err //nolint:wrapcheck // the version service names the write
			}
		}
		if s.deletes != nil {
			if err := s.deletes.DeletingModule(ctx, m.Account, m.ID); err != nil {
				return err //nolint:wrapcheck // the events domain names the write
			}
		}
		if err := s.store.Delete(ctx, m.Account, m.ID); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if err := s.changed(ctx, m.Account, m.ID); err != nil {
			return err
		}
		return audit.Change(ctx, p, audit.ModuleDelete, resource(m)) //nolint:wrapcheck // the trail names the write
	})
	return m, err //nolint:wrapcheck // each step in the transaction names itself
}

// ErrPublic refuses deleting a public module, which anyone may have
// installed.
//
// ref: decision 0014 § "Sharing"; capture C368
var ErrPublic = errors.New("a public module cannot be deleted")
