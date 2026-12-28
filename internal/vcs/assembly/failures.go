package assembly

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/feedback"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/push"
)

// reportTimeout bounds the writing of a report, which outlives the job's
// own deadline: a job that ran out of time has failed too.
const reportTimeout = 10 * time.Second

// failures reports the jobs that end without having done their work, so an
// account hears that its repository host refused infraweave.
//
// ref: decision 0015 § "One event model"
type failures struct {
	db      tx.Beginner
	events  internalerror.Outbox
	stacks  stacksapi.Stacks
	modules registryapi.Modules
}

// failed is what a failed job worked on: a stack or a module, or neither
// when the job concerns the account, and the run it was for.
type failed struct {
	stack, module, run kernel.ULID
	notification       *notification
}

// notification is the policy and space of a comment that a notification
// policy asked for. Its failure is the notification's, which no policy reads,
// so that a policy that comments on errors can't cause the next one.
type notification struct{ policy, space kernel.ULID }

// reporting is handler with its last failure reported under code and text.
// subject reads what the job worked on from its payload, in the report's
// transaction; nil is the account.
func (f failures) reporting(code, text string, subject func(context.Context, json.RawMessage) (failed, error), handler queue.Handler) queue.Handler {
	return func(ctx context.Context, job queue.Job) error {
		return f.ended(ctx, job, handler(ctx, job), code, text, func(ctx context.Context) (failed, error) {
			if subject == nil {
				return failed{}, nil
			}
			return subject(ctx, job.Payload)
		})
	}
}

// ended is err, reported when job is over because of it. A lost lease is
// another worker's job, and a server that is stopping has not failed.
func (f failures) ended(ctx context.Context, job queue.Job, err error, code, text string, subject func(context.Context) (failed, error)) error {
	if !job.Ends(err) || errors.Is(err, queue.ErrLeaseLost) || errors.Is(ctx.Err(), context.Canceled) {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), reportTimeout)
	defer cancel()
	unreported := tx.Do(ctx, f.db, tx.Options{}, func(ctx context.Context) error {
		on, serr := subject(ctx)
		if serr != nil {
			return serr
		}
		account := kernel.AccountID{ULID: job.Account}
		report := internalerror.Report{Account: account, Document: internalerror.Document{
			Error: text, Message: err.Error(), Code: code, Cause: internalerror.Integration,
		}}
		if !on.run.IsZero() {
			report.Run = &on.run
		}
		// The space of a stack or a module that is gone stays unknown.
		switch {
		case on.notification != nil:
			report.Space, report.Cause, report.Code = on.notification.space, internalerror.Delivery, "delivery.pull_request"
			report.Error = "A notification to pull_request could not be sent."
			report.Component = internalerror.Component{Kind: internalerror.PolicyComponent, ID: on.notification.policy}
		case !on.stack.IsZero():
			report.Component = internalerror.Component{Kind: internalerror.Stack, ID: on.stack}
			st, rerr := f.stacks.Get(ctx, account, on.stack)
			if rerr != nil && !errors.Is(rerr, stacksapi.ErrNotFound) {
				return rerr //nolint:wrapcheck // the stacks domain names the read
			}
			report.Space = st.Space
		case !on.module.IsZero():
			report.Component = internalerror.Component{Kind: internalerror.Module, ID: on.module}
			m, rerr := f.modules.Get(ctx, account, on.module)
			if rerr != nil && !errors.Is(rerr, registryapi.ErrNotFound) {
				return rerr //nolint:wrapcheck // the registry names the read
			}
			report.Space = m.Space
		}
		return internalerror.Append(ctx, f.events, report) //nolint:wrapcheck // names the report
	})
	if unreported != nil {
		return errors.Join(err, unreported)
	}
	return err
}

// The subjects read a payload the handler may have refused. What does not
// decode is left zero, and its failure is the account's.

func checkFailed(_ context.Context, payload json.RawMessage) (failed, error) {
	var r feedback.CheckRequest
	_ = json.Unmarshal(payload, &r)
	if r.Binding.Module {
		return failed{module: r.Binding.Stack, run: r.Binding.Run}, nil
	}
	return failed{stack: r.Binding.Stack, run: r.Binding.Run}, nil
}

func deploymentFailed(_ context.Context, payload json.RawMessage) (failed, error) {
	var r feedback.DeploymentRequest
	_ = json.Unmarshal(payload, &r)
	return failed{stack: r.Deployment.Stack.ID, run: r.Deployment.Run.ID}, nil
}

func evaluationFailed(_ context.Context, payload json.RawMessage) (failed, error) {
	var e push.Evaluation
	_ = json.Unmarshal(payload, &e)
	return failed{stack: e.Stack, module: e.Module}, nil
}

// commentFailed reads the comment a job names with read, since the payload
// holds only its ID.
func commentFailed(read func(context.Context, kernel.AccountID, kernel.ULID) (feedback.Comment, error)) func(context.Context, json.RawMessage) (failed, error) {
	return func(ctx context.Context, payload json.RawMessage) (failed, error) {
		var r struct {
			Account kernel.AccountID `json:"account"`
			ID      kernel.ULID      `json:"id"`
		}
		_ = json.Unmarshal(payload, &r)
		c, err := read(ctx, r.Account, r.ID)
		if errors.Is(err, feedback.ErrNoComment) {
			return failed{}, nil
		}
		if err == nil && c.Run.IsZero() {
			return failed{notification: &notification{policy: c.Policy, space: c.Space}}, nil
		}
		return failed{stack: c.Stack, run: c.Run}, err
	}
}
