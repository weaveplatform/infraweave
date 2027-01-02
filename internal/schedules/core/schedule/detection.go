package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Detection is a stack's drift detection configuration: the cron
// expressions Cron, read in Timezone, at whose times a drift detection run
// is created; whether a run that finds drift is reconciled by a tracked
// run, and whether detection fires whatever the stack's state. NextFire is
// the next time it fires and FiredAt the latest fire time a fire job acted
// on, nil until one did and again after each write. Run is the latest run
// it created, a detection or the reconciliation of one, nil until one is.
// Version counts its writes.
type Detection struct {
	Account     kernel.AccountID
	Stack       kernel.ULID
	Cron        []string
	Timezone    string
	Reconcile   bool
	IgnoreState bool
	NextFire    *time.Time
	FiredAt     *time.Time
	Run         *kernel.ULID
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Version     int64
}

// DetectionInput is a drift detection configuration as a create or a
// replace names it. Timezone is nil when it names none, which is UTC.
type DetectionInput struct {
	Cron        []string
	Timezone    *string
	Reconcile   bool
	IgnoreState bool
}

// Exists is a drift detection configuration a create finds its stack
// already has.
type Exists struct{ Stack string }

func (e *Exists) Error() string {
	return fmt.Sprintf("schedules: stack %q has a drift detection configuration", e.Stack)
}

// detectionInvalid is the detail of a refused drift detection input.
const detectionInvalid = "The drift detection configuration is refused."

// checkDetection refuses in and answers the configuration it describes,
// with its next fire time after now: one or more cron expressions, in an
// IANA timezone that is UTC when absent. An expression that fires every
// minute is accepted, as every other is.
//
// ref: decision 0022 § "Input strictness (PD-09): a rule per input"
// ref: capture C157
func (s *Service) checkDetection(in DetectionInput) (Detection, error) {
	if len(in.Cron) == 0 {
		return Detection{}, &kernel.Invalid{Detail: detectionInvalid, Errors: []kernel.FieldError{{
			Pointer: "/schedule", Reason: kernel.ReasonRequired,
			Message: "Drift detection fires on one or more cron expressions; name at least one.",
		}}}
	}
	zone, next, errs := cronTiming(in.Cron, in.Timezone, s.now(), "/schedule")
	if len(errs) > 0 {
		return Detection{}, &kernel.Invalid{Detail: detectionInvalid, Errors: errs}
	}
	return Detection{
		Cron: slices.Clone(in.Cron), Timezone: zone, Reconcile: in.Reconcile,
		IgnoreState: in.IgnoreState, NextFire: &next,
	}, nil
}

// Detection reads the drift detection configuration of p's account's
// stack slug; a *Missing when the stack has none.
func (s *Service) Detection(ctx context.Context, p kernel.Principal, slug string) (Detection, error) {
	st, err := s.stack(ctx, p.AccountID, slug, false)
	if err != nil {
		return Detection{}, err
	}
	return s.detection(ctx, p.AccountID, st, false)
}

// CreateDetection creates the drift detection configuration of p's
// account's stack slug from in, holding the stack; an *Exists when the
// stack has one. The route has decided DRIFT_DETECTION_INTEGRATION_CREATE
// on the stack's space. A stack on the public worker pool, or on a pool
// that disables drift detection, takes one as any other.
func (s *Service) CreateDetection(ctx context.Context, p kernel.Principal, remoteIP, slug string, in DetectionInput) (Detection, error) {
	base, err := s.checkDetection(in)
	if err != nil {
		return Detection{}, err
	}
	var out Detection
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		st, err := s.stack(ctx, p.AccountID, slug, true)
		if err != nil {
			return err
		}
		now := s.now().UTC()
		d := base
		d.Account, d.Stack, d.CreatedAt, d.UpdatedAt, d.Version = p.AccountID, st.ID, now, now, 1
		err = s.detections.CreateDetection(ctx, d)
		if errors.Is(err, ErrDetectionExists) {
			return &Exists{Stack: slug}
		}
		if err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		out = d
		return s.store.Audit(ctx, detectionEntry(p, remoteIP, audit.DriftDetectionIntegrationCreate, "CREATE", st)) //nolint:wrapcheck // as above
	})
	return out, err //nolint:wrapcheck // each step in the transaction names itself
}

// UpdateDetection replaces the drift detection configuration of p's
// account's stack slug with in, when expect accepts its version, holding
// the stack; a *Missing when the stack has none.
func (s *Service) UpdateDetection(ctx context.Context, p kernel.Principal, remoteIP, slug string, expect kernel.Expect, in DetectionInput) (Detection, error) {
	base, err := s.checkDetection(in)
	if err != nil {
		return Detection{}, err
	}
	var out Detection
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		st, err := s.stack(ctx, p.AccountID, slug, true)
		if err != nil {
			return err
		}
		old, err := s.detection(ctx, p.AccountID, st, true)
		if err != nil {
			return err
		}
		if err := expect.Check(old.Version); err != nil {
			return err //nolint:wrapcheck // kernel.ErrStale is the answer
		}
		d := base
		d.Account, d.Stack, d.Run, d.CreatedAt = old.Account, old.Stack, old.Run, old.CreatedAt
		d.UpdatedAt, d.Version = s.now().UTC(), old.Version+1
		if err := s.detections.WriteDetection(ctx, d); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		out = d
		return s.store.Audit(ctx, detectionEntry(p, remoteIP, audit.DriftDetectionIntegrationUpdate, "UPDATE", st)) //nolint:wrapcheck // as above
	})
	return out, err //nolint:wrapcheck // each step in the transaction names itself
}

// DeleteDetection deletes the drift detection configuration of p's
// account's stack slug, when expect accepts its version, and answers it as
// it was; a *Missing when the stack has none.
func (s *Service) DeleteDetection(ctx context.Context, p kernel.Principal, remoteIP, slug string, expect kernel.Expect) (Detection, error) {
	var out Detection
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		st, err := s.stack(ctx, p.AccountID, slug, false)
		if err != nil {
			return err
		}
		d, err := s.detection(ctx, p.AccountID, st, true)
		if err != nil {
			return err
		}
		if err := expect.Check(d.Version); err != nil {
			return err //nolint:wrapcheck // kernel.ErrStale is the answer
		}
		if err := s.detections.DeleteDetection(ctx, p.AccountID, st.ID); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		out = d
		return s.store.Audit(ctx, detectionEntry(p, remoteIP, audit.DriftDetectionIntegrationDelete, "DELETE", st)) //nolint:wrapcheck // as above
	})
	return out, err //nolint:wrapcheck // each step in the transaction names itself
}

// detection reads acct's stack st's configuration, locked when lock is
// set; a *Missing when it has none.
func (s *Service) detection(ctx context.Context, acct kernel.AccountID, st stacksapi.Stack, lock bool) (Detection, error) {
	d, err := s.detections.GetDetection(ctx, acct, st.ID, lock)
	if errors.Is(err, ErrNotFound) {
		return Detection{}, &Missing{Kind: "drift detection configuration on stack", ID: st.Slug}
	}
	return d, err //nolint:wrapcheck // the store names the read
}

// DriftDetections reads each of stacks' drift detection configuration as
// the stack view shows it, keyed by stack ID; its next fire time is nil
// while the run it created last, a detection or its reconciliation, has
// not ended.
func (s *Service) DriftDetections(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]stacksapi.DriftDetection, error) {
	out := map[kernel.ULID]stacksapi.DriftDetection{}
	if len(stacks) == 0 {
		return out, nil
	}
	all, err := s.detections.DetectionsOf(ctx, acct, stacks)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	runs := make([]kernel.ULID, 0, len(all))
	for _, d := range all {
		if d.Run != nil {
			runs = append(runs, *d.Run)
		}
	}
	busy, err := s.notEnded(ctx, acct, runs)
	if err != nil {
		return nil, err
	}
	for stack, d := range all {
		out[stack] = d.Projection(d.Run != nil && busy[*d.Run])
	}
	return out, nil
}

// DetectionView is d as the stack view shows it, its next fire time nil
// while the run it created last has not ended.
func (s *Service) DetectionView(ctx context.Context, d Detection) (stacksapi.DriftDetection, error) {
	if d.Run == nil {
		return d.Projection(false), nil
	}
	busy, err := s.notEnded(ctx, d.Account, []kernel.ULID{*d.Run})
	if err != nil {
		return stacksapi.DriftDetection{}, err
	}
	return d.Projection(busy[*d.Run]), nil
}

// notEnded is which of acct's runs have not ended.
func (s *Service) notEnded(ctx context.Context, acct kernel.AccountID, runs []kernel.ULID) (map[kernel.ULID]bool, error) {
	out := map[kernel.ULID]bool{}
	if len(runs) == 0 {
		return out, nil
	}
	ids, err := s.ends.NotEnded(ctx, acct, runs)
	if err != nil {
		return nil, err //nolint:wrapcheck // the runs domain names the read
	}
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

// Projection is d as the stacks domain's view reads it; busy, a detection
// or its reconciliation in progress, leaves out its next fire time.
func (d Detection) Projection(busy bool) stacksapi.DriftDetection {
	p := stacksapi.DriftDetection{
		Cron: slices.Clone(d.Cron), Timezone: d.Timezone, Reconcile: d.Reconcile,
		IgnoreState: d.IgnoreState, NextFire: d.NextFire,
	}
	if busy {
		p.NextFire = nil
	}
	return p
}

// detectionResource is the audit trail's resource type of a drift
// detection configuration.
//
// ref: decision 0015 § "Audit trail"
const detectionResource = "DRIFT_DETECTION_INTEGRATION"

// detectionEntry is the audit entry of p's action on the drift detection
// configuration of the stack st, from remoteIP. The configuration has no
// ID of its own, so the resource names the stack's.
func detectionEntry(p kernel.Principal, remoteIP, action, eventType string, st stacksapi.Stack) kernel.AuditEntry {
	// Both fields are strings, so the metadata always encodes.
	meta, _ := json.Marshal(struct {
		ID    string `json:"id"`
		Stack string `json:"stackId"`
	}{st.ID.String(), st.Slug})
	return kernel.AuditEntry{
		AccountID: p.AccountID.ULID,
		Actor:     audit.ActorOf(p),
		Action:    action,
		EventType: eventType,
		AffectedResource: kernel.AuditResource{
			Type: detectionResource, ID: st.ID.String(), Metadata: meta,
		},
		RemoteIP: remoteIP,
	}
}
