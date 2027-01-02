package lock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/state/core/model"
	"github.com/weaveplatform/infraweave/internal/state/core/port"
	"github.com/weaveplatform/infraweave/internal/state/core/stackaudit"
	"github.com/weaveplatform/infraweave/internal/state/core/workspace"
)

// Deps are what the lock service takes: DB, which it opens its
// transactions on; Store; Stacks, which names the stack an audit entry
// records; and Workspaces, which opens and finds the workspace a lock is on.
type Deps struct {
	DB         tx.Beginner
	Store      port.Store
	Stacks     port.Stacks
	Workspaces *workspace.Service
}

// Service takes, releases and breaks workspaces' locks.
type Service struct {
	db         tx.Beginner
	store      port.Store
	stacks     port.Stacks
	workspaces *workspace.Service
}

// New returns the service over d.
func New(d Deps) *Service {
	return &Service{db: d.DB, store: d.Store, stacks: d.Stacks, workspaces: d.Workspaces}
}

// Conflict is a lock that cannot be taken or released, or a write that
// cannot be made, for Holder, whose LockInfo the backend answers with
// 423; a Holder with no ID is no lock, of the LockInfo {}.
//
// ref: decision 0010 § "Locks"
type Conflict struct{ Holder model.Lock }

func (c *Conflict) Error() string {
	if c.Holder.ID == "" {
		return "state: the workspace holds no lock"
	}
	return fmt.Sprintf("state: the workspace is locked by %s for run %s", c.Holder.ID,
		c.Holder.Run)
}

var (
	// ErrNoWorkspace reports an unlock of a workspace no lock was ever
	// taken on.
	ErrNoWorkspace = errors.New("state: no such workspace")
	// ErrBreak reports a release of another run's lock, or of every lock,
	// by a caller not granted the exclusive lock.
	ErrBreak = errors.New("state: only a run that may write the state releases another's lock")
)

// Lock takes want on t's workspace for want.Run, making the workspace
// exist under its stack's hold. It answers a *Conflict naming the lock
// that refuses it: an exclusive lock refuses every other, and a shared
// lock refuses an exclusive one. A lock the run already holds with the
// same ID and mode is granted again.
//
// ref: decision 0010 § "Locks"
func (s *Service) Lock(ctx context.Context, t model.Target, want model.Lock) error {
	//nolint:wrapcheck // each step in the transaction names itself
	return tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		if err := s.workspaces.Open(ctx, t.Account, t.Stack, t.Workspace); err != nil {
			return err
		}
		if _, err := s.store.LockWorkspace(ctx, t); err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		held, err := s.store.Locks(ctx, t)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		holder, again := decide(held, want)
		switch {
		case holder != nil:
			return &Conflict{Holder: *holder}
		case again:
			return nil
		}
		return s.store.AddLock(ctx, t, want) //nolint:wrapcheck // the store names the write
	})
}

// Unlock is a release of a lock on a workspace: ID is the LockInfo's ID,
// empty for a force-unlock, which releases every lock held there. Break
// is set for a caller granted the exclusive lock, which alone may release
// another run's lock; RemoteIP is the caller's address, which an audit
// entry records.
type Unlock struct {
	model.Target
	Run      kernel.ULID
	ID       string
	Break    bool
	RemoteIP string
}

// Unlock releases u's lock, or with an empty ID every lock on its
// workspace. It answers ErrNoWorkspace for a workspace no lock was taken
// on; a *Conflict naming the holder when another lock is held and none
// has u's ID; a *Conflict naming no holder when none is held and u's lock
// was released from under its run, which a repeated release of its own
// lock is not; and ErrBreak, releasing nothing, when u would release
// another run's lock without Break. Releasing another run's lock records
// it as broken and an audit entry naming the caller, the workspace and
// each LockInfo released.
//
// ref: decision 0010 § "Locks"
// ref: decision 0010 § "Constraints"
func (s *Service) Unlock(ctx context.Context, u Unlock) error {
	//nolint:wrapcheck // each step in the transaction names itself
	return tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		ok, err := s.store.LockWorkspace(ctx, u.Target)
		switch {
		case err != nil:
			return err //nolint:wrapcheck // the store names the read
		case !ok:
			return ErrNoWorkspace
		}
		held, err := s.store.Locks(ctx, u.Target)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		release := held
		if u.ID != "" {
			release = nil
			for _, l := range held {
				if l.ID == u.ID {
					release = []model.Lock{l}
				}
			}
			if release == nil && len(held) > 0 {
				return &Conflict{Holder: model.Holder(held)}
			}
			if release == nil {
				return s.unbroken(ctx, u)
			}
		}
		ids, others := make([]string, 0, len(release)), make([]model.Lock, 0, len(release))
		for _, l := range release {
			ids = append(ids, l.ID)
			if l.Run != u.Run {
				others = append(others, l)
			}
		}
		if (u.ID == "" || len(others) > 0) && !u.Break {
			return ErrBreak
		}
		if len(ids) == 0 {
			return nil
		}
		if err := s.store.RemoveLocks(ctx, u.Target, ids); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if len(others) == 0 {
			return nil
		}
		if err := s.store.BreakLocks(ctx, u.Target, others); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return stackaudit.Record(ctx, s.store, s.stacks, broken(u, others)) //nolint:wrapcheck // the store names it
	})
}

// NoHolder is the conflict a write or a release answers when no lock is
// held, whose LockInfo body is the empty object.
func NoHolder() *Conflict { return &Conflict{Holder: model.Lock{Info: json.RawMessage(`{}`)}} }

// unbroken answers u, a release by ID of a lock no one holds: nil, so a
// repeated release is idempotent, unless the lock was released from under
// u's run, which then learns it no longer held it.
func (s *Service) unbroken(ctx context.Context, u Unlock) error {
	broken, err := s.store.Broken(ctx, u.Target, u.ID, u.Run)
	switch {
	case err != nil:
		return err //nolint:wrapcheck // the store names the read
	case broken:
		return NoHolder()
	}
	return nil
}

// RunEnded releases every lock run holds in acct once it reaches state,
// when state is terminal: a run's transition writes only the runs
// domain's tables, so its locks go when its terminal run_updated arrives.
//
// ref: decision 0010 § "Locks"
func (s *Service) RunEnded(ctx context.Context, acct kernel.AccountID, run kernel.ULID, state kernel.RunState) error {
	if !state.Terminal() {
		return nil
	}
	return s.store.ReleaseRun(ctx, acct, run) //nolint:wrapcheck // the store names the write
}

// decide is the lock of held that refuses want, or whether want's run
// already holds it with the same ID and mode. A lock of the same ID that
// differs refuses it, so no run takes over another's lock by its ID.
func decide(held []model.Lock, want model.Lock) (*model.Lock, bool) {
	for _, l := range held {
		if l.ID == want.ID {
			if l.Mode == want.Mode && l.Run == want.Run {
				return nil, true
			}
			return &l, false
		}
	}
	if len(held) == 0 {
		return nil, false
	}
	if h := model.Holder(held); h.Mode == model.Exclusive || want.Mode == model.Exclusive {
		return &h, false
	}
	return nil, false
}

// Audit names of a broken lock's entry.
const (
	ActionBreakLock = audit.StackStateLockBreak
	ResourceRun     = "RUN"
)

// broken is the audit entry of u releasing others, locks of other runs.
func broken(u Unlock, others []model.Lock) kernel.AuditEntry {
	released := make([]json.RawMessage, 0, len(others))
	for _, l := range others {
		released = append(released, l.Info)
	}
	// Each LockInfo was checked as JSON before it was stored, so the
	// metadata always encodes.
	meta, _ := json.Marshal(struct {
		Workspace string            `json:"workspace"`
		Released  []json.RawMessage `json:"released"`
	}{u.Workspace, released})
	return kernel.AuditEntry{
		AccountID: u.Account.ULID,
		Actor:     kernel.AuditActor{Username: audit.Infraweave, Run: u.Run},
		Action:    ActionBreakLock,
		EventType: "DELETE",
		AffectedResource: kernel.AuditResource{
			Type: stackaudit.ResourceStack, ID: u.Stack.String(), Metadata: meta,
		},
		RelatedResource: &kernel.AuditResource{Type: ResourceRun, ID: u.Run.String()},
		RemoteIP:        u.RemoteIP,
	}
}
