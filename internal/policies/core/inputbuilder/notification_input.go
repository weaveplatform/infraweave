package inputbuilder

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/policies/core/inputs"
)

// BuildNotificationInput uses the same field models and validation as the
// published contract; facts of no event, or of more than one, are
// policyapi.ErrInput.
func (Builder) BuildNotificationInput(ctx context.Context, facts policyapi.NotificationFacts) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, fmt.Errorf("build notification input: %w", err)
	}
	b := &inputBuilder{}
	document := inputs.NotificationInput{Account: inputs.Value(inputs.Account{Name: inputs.Value(facts.AccountName)})}
	webhooks := make([]inputs.WebhookEndpoint, 0, len(facts.Webhooks))
	for _, w := range facts.Webhooks {
		webhooks = append(webhooks, inputs.WebhookEndpoint{ID: inputs.Value(w.ID), Labels: inputs.Value(append([]string{}, w.Labels...))})
	}
	document.WebhookEndpoints = inputs.Value(webhooks)
	events := 0
	if facts.Run != nil {
		events++
		document.RunUpdated = inputs.Value(b.runUpdated(*facts.Run))
	}
	if e := facts.InternalError; e != nil {
		events++
		document.InternalError = inputs.Value(inputs.InternalError{Error: inputs.Value(e.Error), Message: inputs.Value(e.Message), Severity: inputs.Value(e.Severity)})
	}
	if facts.ModuleVersion != nil {
		events++
		b.invalid = b.invalid || json.Unmarshal(facts.ModuleVersion, &document.ModuleVersion) != nil
	}
	if facts.WorkerUsage != nil {
		events++
		b.invalid = b.invalid || json.Unmarshal(facts.WorkerUsage, &document.WorkerUsage) != nil
	}
	if b.invalid || events != 1 || facts.AccountName == "" {
		return nil, policyapi.ErrInput
	}
	raw, err := json.Marshal(document)
	if err != nil {
		return nil, fmt.Errorf("encode notification input: %w", policyapi.ErrInput)
	}
	if err := inputs.Validate(string(policyapi.Notification), raw); err != nil {
		return nil, policyapi.ErrInput
	}
	return raw, nil
}

// runUpdated is a run's change of state. A module takes the stack's place
// for its test run, as it does in an approval's input.
func (b *inputBuilder) runUpdated(f policyapi.RunUpdatedFacts) inputs.RunUpdated {
	owner := f.Subject
	if owner.Stack.ID.IsZero() == (owner.Module == nil) {
		b.invalid = true
		return inputs.RunUpdated{}
	}
	var stack inputs.Stack
	if owner.Module != nil {
		stack = b.moduleStack(owner)
	} else {
		stack = b.stack(owner.Stack)
	}
	receipts := make([]inputs.Receipt, 0, len(f.Receipts))
	for _, r := range f.Receipts {
		receipts = append(receipts, inputs.Receipt{
			Type: inputs.Value(r.Type), Name: inputs.Value(r.Name),
			Outcome: inputs.Value(strings.ToLower(r.Outcome)), Flags: inputs.Value(append([]string{}, r.Flags...)),
		})
	}
	out := inputs.RunUpdated{
		State: inputs.Value(string(owner.Run.State)), Note: inputs.Value(f.Note), Username: inputs.Value(f.Username),
		Run: inputs.Value(b.notificationRun(owner.Run, f.History)), Stack: inputs.Value(stack),
		PolicyReceipts: inputs.Value(receipts), PlanPolicyDecision: inputs.Null[inputs.PlanOutcome](), Timing: inputs.Null[[]inputs.StateTiming](),
		URLs: inputs.Value(inputs.RunURLs{Run: inputs.Value(f.URL)}),
	}
	if p := f.Plan; p != nil {
		out.PlanPolicyDecision = inputs.Value(inputs.PlanOutcome{
			Deny: inputs.Value(append([]string{}, p.Deny...)), Warn: inputs.Value(append([]string{}, p.Warn...)), Info: inputs.Value(append([]string{}, p.Info...)),
		})
	}
	if len(f.Timing) > 0 {
		timing := make([]inputs.StateTiming, 0, len(f.Timing))
		for _, t := range f.Timing {
			timing = append(timing, inputs.StateTiming{State: inputs.Value(string(t.State)), Duration: inputs.Value(t.Duration.Nanoseconds())})
		}
		out.Timing = inputs.Value(timing)
	}
	return out
}

func (b *inputBuilder) notificationRun(facts policyapi.RunFacts, history []policyapi.TransitionFacts) inputs.NotificationRun {
	r := b.run(facts)
	out := inputs.NotificationRun{
		ID: r.ID, Type: r.Type, State: r.State, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt,
		TriggeredBy: r.TriggeredBy, Branch: r.Branch, Commit: r.Commit, Flags: r.Flags,
		BasedOnLocalWorkspace: r.BasedOnLocalWorkspace, DriftDetection: r.DriftDetection,
		ForceApplyMode: r.ForceApplyMode, Command: r.Command, RuntimeConfig: r.RuntimeConfig,
		Changes: r.Changes, UserProvidedMetadata: r.UserProvidedMetadata, Trigger: r.Trigger,
		StatesHistory: inputs.Value(b.transitions(history)),
	}
	return out
}

func (b *inputBuilder) transitions(history []policyapi.TransitionFacts) []inputs.StateTransition {
	out := make([]inputs.StateTransition, 0, len(history))
	for _, transition := range history {
		out = append(out, inputs.StateTransition{
			NewState: inputs.Value(string(transition.State)), Note: fact(b, transition.Note), Username: fact(b, transition.Username),
		})
	}
	return out
}
