package lock

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/state/core/model"
	"github.com/weaveplatform/infraweave/internal/state/core/stackaudit"
	"github.com/weaveplatform/infraweave/internal/state/core/workspace"
)

// UnlockWorkspace releases every lock held on p's account's workspace
// raw, in one transaction under the workspace row's lock, and answers the
// workspace, free. A free workspace answers as it is, recording nothing;
// releasing any lock records an audit entry naming p, calling from
// remoteIP, and each LockInfo released. A run whose lock goes this way
// gets 423 on its next write and on its own release of it. The route has
// decided STACK_WORKSPACE_UNLOCK on the stack's space.
//
// ref: decision 0010 § "Locks"
func (s *Service) UnlockWorkspace(ctx context.Context, p kernel.Principal, remoteIP, raw string) (model.Workspace, error) {
	var out model.Workspace
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		w, err := s.workspaces.ByID(ctx, p.AccountID, raw)
		if err != nil {
			return err //nolint:wrapcheck // the workspace service names the read
		}
		ok, err := s.store.LockWorkspace(ctx, w.Target(p.AccountID))
		switch {
		case err != nil:
			return err //nolint:wrapcheck // the store names the read
		case !ok:
			return fmt.Errorf("%w: %s", workspace.ErrNotFound, w.ID)
		}
		if _, err := s.release(ctx, p, remoteIP, w); err != nil {
			return err
		}
		w.Locked, w.TriggeredBy = false, ""
		out = w
		return nil
	})
	return out, err //nolint:wrapcheck // each step in the transaction names itself
}

// UnlockStack releases every lock held on each workspace of p's
// account's stack slug, in one transaction under the rows' locks, taken
// in name order, and answers the workspaces it unlocked, by name; a free
// workspace is left out and records nothing. Each one unlocked records an
// audit entry as UnlockWorkspace does. The route has decided
// STACK_WORKSPACE_UNLOCK on the stack's space.
//
// ref: decision 0010 § "Locks"
func (s *Service) UnlockStack(ctx context.Context, p kernel.Principal, remoteIP, slug string) ([]model.Workspace, error) {
	st, err := s.stacks.BySlug(ctx, p.AccountID, slug)
	if err != nil {
		return nil, err //nolint:wrapcheck // the stacks domain names the read
	}
	var out []model.Workspace
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		out = []model.Workspace{}
		all, err := s.store.LockStackWorkspaces(ctx, p.AccountID, st.ID)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		for _, w := range all {
			released, err := s.release(ctx, p, remoteIP, w)
			if err != nil {
				return err
			}
			if released {
				w.Locked, w.TriggeredBy = false, ""
				out = append(out, w)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // each step in the transaction names itself
	}
	return out, nil
}

// release deletes every lock held on w, whose row the context's
// transaction has locked, records each as broken, so its run's own
// release answers 423, and records p's break of them from remoteIP on the
// trail; false when none was held.
//
// ref: decision 0010 § "Locks"
func (s *Service) release(ctx context.Context, p kernel.Principal, remoteIP string, w model.Workspace) (bool, error) {
	t := w.Target(p.AccountID)
	held, err := s.store.Locks(ctx, t)
	if err != nil || len(held) == 0 {
		return false, err //nolint:wrapcheck // the store names the read
	}
	ids := make([]string, len(held))
	for i, l := range held {
		ids[i] = l.ID
	}
	if err := s.store.RemoveLocks(ctx, t, ids); err != nil {
		return false, err //nolint:wrapcheck // the store names the write
	}
	if err := s.store.BreakLocks(ctx, t, held); err != nil {
		return false, err //nolint:wrapcheck // the store names the write
	}
	//nolint:wrapcheck // the store names the write
	return true, stackaudit.Record(ctx, s.store, s.stacks, unlocked(p, remoteIP, w, held))
}

// unlocked is the audit entry of p releasing held, the locks on w, from
// remoteIP, with p as the actor.
//
// ref: decision 0015 § "Audit trail"
func unlocked(p kernel.Principal, remoteIP string, w model.Workspace, held []model.Lock) kernel.AuditEntry {
	released := make([]json.RawMessage, len(held))
	for i, l := range held {
		released[i] = l.Info
	}
	// Each LockInfo was checked as JSON before it was stored, so the
	// metadata always encodes.
	meta, _ := json.Marshal(struct {
		Workspace   string            `json:"workspace"`
		WorkspaceID string            `json:"workspaceId"`
		Released    []json.RawMessage `json:"released"`
	}{w.Name, w.ID.String(), released})
	return kernel.AuditEntry{
		AccountID: p.AccountID.ULID,
		Actor:     audit.ActorOf(p),
		Action:    ActionBreakLock,
		EventType: "DELETE",
		AffectedResource: kernel.AuditResource{
			Type: stackaudit.ResourceStack, ID: w.Stack.String(), Metadata: meta,
		},
		RemoteIP: remoteIP,
	}
}
