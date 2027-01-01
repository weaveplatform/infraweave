package external

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Status is an external dependency's status.
type Status string

// The statuses.
const (
	Pending  Status = "PENDING"
	Finished Status = "FINISHED"
	Failed   Status = "FAILED"
	Skipped  Status = "SKIPPED"
)

// Valid reports whether s is one of the statuses.
func (s Status) Valid() bool {
	return s == Pending || s == Finished || s == Failed || s == Skipped
}

// MaxID bounds an external dependency ID's characters; the operation's
// dependencyId has it as its maxLength, and the external_dependencies
// table checks it.
const MaxID = 255

// ValidID reports whether id is an ID a run can carry: 1 to MaxID
// characters.
func ValidID(id string) bool {
	n := utf8.RuneCountInString(id)
	return n >= 1 && n <= MaxID
}

// Dependency is an external dependency a run carries: its ID, its status,
// when the run was created with it, and when a mark completed it, nil
// while it is PENDING.
type Dependency struct {
	ID          string
	Status      Status
	CreatedAt   time.Time
	CompletedAt *time.Time
}

// Hold is what deps make of a run waiting in QUEUED: failed is the ID of
// the first FAILED one, empty for none, and settled whether every one is
// FINISHED or SKIPPED, as it is for none.
//
// ref: decision 0008 § "From QUEUED to READY"
func Hold(deps []Dependency) (failed string, settled bool) {
	settled = true
	for _, d := range deps {
		switch d.Status {
		case Failed:
			return d.ID, false
		case Pending:
			settled = false
		case Finished, Skipped:
		}
	}
	return "", settled
}

// Carrier is a run that carries an external dependency: the run, its
// stack and its state.
type Carrier struct {
	Run   kernel.ULID
	Stack kernel.ULID
	State kernel.RunState
}

// Store is the marking's storage port. Each method joins the transaction
// its context carries.
type Store interface {
	// Mark records status as acct's id's, at at, locking its row until the
	// transaction ends, and reports false, recording nothing, when the ID
	// is completed already.
	Mark(ctx context.Context, acct kernel.AccountID, id string, status Status, at time.Time) (bool, error)
	// Carriers reads acct's runs that carry id, in the order of their IDs.
	Carriers(ctx context.Context, acct kernel.AccountID, id string) ([]Carrier, error)
	// Resolve sets status, completed at at unless it is PENDING, on each of
	// acct's runs' records of id.
	Resolve(ctx context.Context, acct kernel.AccountID, id string, status Status, at time.Time) error
}

// Deps are what the marking reads and writes through. Now defaults to
// time.Now.
type Deps struct {
	DB     tx.Beginner
	Store  Store
	Stacks stacksapi.Stacks
	Authz  accessapi.Authorizer
	Jobs   lifecycle.Jobs
	Now    func() time.Time
}

// Service marks external dependencies.
type Service struct{ d Deps }

// New returns the service over d.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d: d}
}

// ErrCompleted refuses a mark of an ID a mark completed already.
var ErrCompleted = errors.New("runs: the external dependency is already completed")

// Denied refuses a mark whose caller lacks Action in the space of a
// carrying run's stack.
type Denied struct{ Action accessapi.Action }

func (d *Denied) Error() string {
	return fmt.Sprintf("runs: marking the external dependency needs %s in the space of each run that carries it", d.Action)
}

// Result is a mark's answer: whether no run carries the ID, and the status
// it was marked with.
type Result struct {
	Phantom bool
	Status  Status
}

// Mark marks p's account's id with status in one transaction. An ID that
// is not 1 to MaxID characters, or a status that is none of the statuses,
// is a *kernel.Invalid; a caller without SPACE_WRITE in the space of a
// carrying run's stack is a *Denied, and a completed ID ErrCompleted, each
// changing nothing.
func (s *Service) Mark(ctx context.Context, p kernel.Principal, id string, status Status) (Result, error) {
	if err := check(id, status); err != nil {
		return Result{}, err
	}
	var out Result
	err := tx.Do(ctx, s.d.DB, tx.Options{}, func(ctx context.Context) error {
		now := s.d.Now().UTC().Truncate(time.Microsecond)
		ok, err := s.d.Store.Mark(ctx, p.AccountID, id, status, now)
		if err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if !ok {
			return ErrCompleted
		}
		carriers, err := s.d.Store.Carriers(ctx, p.AccountID, id)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		queued, err := s.authorize(ctx, p, carriers)
		if err != nil {
			return err
		}
		if err := s.d.Store.Resolve(ctx, p.AccountID, id, status, now); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if status != Pending {
			for _, stack := range queued {
				if _, err := s.d.Jobs.EnqueueTx(ctx, lifecycle.ScheduleKind,
					lifecycle.Schedule{Stack: stack}, queue.Account(p.AccountID.ULID),
					queue.UniqueKey("stack:"+stack.String())); err != nil {
					return err //nolint:wrapcheck // the queue names the kind
				}
			}
		}
		out = Result{Phantom: len(carriers) == 0, Status: status}
		ctx = audit.WithDetails(ctx, map[string]string{"dependencyId": id})
		if len(carriers) == 0 {
			//nolint:wrapcheck // the trail names the write
			return audit.Change(ctx, p, audit.RunCompleteExternalDependency, kernel.AuditResource{ID: id})
		}
		for _, c := range carriers {
			if err := lifecycle.Audit(ctx, p, audit.RunCompleteExternalDependency,
				lifecycle.Run{ID: c.Run}, stacksapi.Stack{ID: c.Stack}); err != nil {
				return err //nolint:wrapcheck // the trail names the write
			}
		}
		return nil
	})
	return out, err //nolint:wrapcheck // each step names itself
}

// check refuses an id or a status the operation does not take.
func check(id string, status Status) error {
	var errs []kernel.FieldError
	if !ValidID(id) {
		errs = append(errs, kernel.FieldError{
			Pointer: "#/path/dependencyId", Reason: kernel.ReasonRule,
			Message: fmt.Sprintf("An external dependency ID has 1 to %d characters.", MaxID),
		})
	}
	if !status.Valid() {
		errs = append(errs, kernel.FieldError{
			Pointer: "/status", Reason: kernel.ReasonEnum,
			Message: "The status is one of PENDING, FINISHED, FAILED and SKIPPED.",
		})
	}
	if len(errs) > 0 {
		return &kernel.Invalid{Detail: "The mark is refused.", Errors: errs}
	}
	return nil
}

// authorize refuses p unless it holds SPACE_WRITE in the space of each
// carrier's stack, and answers the stacks with a carrier in QUEUED. A
// stack deleted since its run was read has no runs left to mark.
func (s *Service) authorize(ctx context.Context, p kernel.Principal, carriers []Carrier) ([]kernel.ULID, error) {
	var stacks, queued []kernel.ULID
	for _, c := range carriers {
		if c.State == kernel.RunStateQueued && !slices.Contains(queued, c.Stack) {
			queued = append(queued, c.Stack)
		}
		if !slices.Contains(stacks, c.Stack) {
			stacks = append(stacks, c.Stack)
		}
	}
	spaces := map[kernel.ULID]bool{}
	for _, id := range stacks {
		st, err := s.d.Stacks.Get(ctx, p.AccountID, id)
		if errors.Is(err, stacksapi.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err //nolint:wrapcheck // the stacks domain names the read
		}
		if spaces[st.Space] {
			continue
		}
		ok, err := s.d.Authz.Authorize(ctx, p, accessapi.ActionSpaceWrite, st.Space)
		if err != nil {
			return nil, err //nolint:wrapcheck // the access domain names the decision
		}
		if !ok {
			return nil, &Denied{Action: accessapi.ActionSpaceWrite}
		}
		spaces[st.Space] = true
	}
	return queued, nil
}
