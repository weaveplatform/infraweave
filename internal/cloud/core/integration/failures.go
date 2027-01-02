package integration

import (
	"context"
	"errors"

	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
)

// refusal is a cloud's refusal of a run's credentials, with what an
// account is told of it. It reads as the error it wraps.
type refusal struct {
	err       error
	code      string
	text      string
	component internalerror.Component
	space     kernel.ULID
}

func (r *refusal) Error() string { return r.err.Error() }
func (r *refusal) Unwrap() error { return r.err }

// ForPhase is phase, with a cloud's refusal reported. The report commits
// apart from the caller's transaction, which the refusal rolls back. Only
// a *kernel.Invalid is reported: it ends the run, while the handover asks
// again after any other failure.
//
// ref: decision 0015 § "One event model"
func (s *Service) ForPhase(ctx context.Context, r cloudapi.PhaseRequest) (cloudapi.Phase, error) {
	phase, err := s.phase(ctx, r)
	refused, ok := errors.AsType[*refusal](err)
	if !ok {
		return phase, err
	}
	invalid, ends := errors.AsType[*kernel.Invalid](refused.err)
	if !ends {
		return phase, refused.err
	}
	if rerr := s.report(tx.Detached(ctx), internalerror.Report{
		Account: r.Account, Space: refused.space, Document: internalerror.Document{
			Error: refused.text, Message: invalid.Detail, Code: refused.code, Component: refused.component, Run: &r.Run,
		},
	}); rerr != nil {
		s.log.ErrorContext(ctx, "a cloud's refusal of a run's credentials could not be reported",
			"run", r.Run.String(), "code", refused.code, "error", rerr)
	}
	return phase, refused.err
}

// report raises r as a failure of an integration.
func (s *Service) report(ctx context.Context, r internalerror.Report) error {
	r.Cause = internalerror.Integration
	//nolint:wrapcheck // names the report
	return tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		return internalerror.Append(ctx, s.events, r) //nolint:wrapcheck // as above
	})
}
