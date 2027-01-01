package core

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/rego"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/policies/internal/combine"
	"github.com/weaveplatform/infraweave/internal/policies/internal/inputs"
	"github.com/weaveplatform/infraweave/internal/policies/internal/sampling"
)

// Evaluate joins the caller's transition. Engine failures become fail-closed
// decision evidence; storage failures roll back the entire transition.
func (s *Service) Evaluate(ctx context.Context, req policyapi.EvaluationRequest) (policyapi.Evaluation, error) {
	if err := checkEvaluation(req); err != nil {
		return policyapi.Evaluation{}, err
	}
	var out policyapi.Evaluation
	err := tx.Do(ctx, s.deps.DB, tx.Options{}, func(ctx context.Context) error {
		rows, space, err := s.selectPolicies(ctx, req)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			out = combineDecisions(req.Type, nil)
			return nil
		}
		input := req.Input
		var inputFailure *policyapi.Failure
		if req.BuildInput != nil {
			input, err = req.BuildInput(ctx)
			if err != nil {
				if !errors.Is(err, policyapi.ErrInput) && !errors.Is(err, inputs.ErrInput) {
					return fmt.Errorf("policies: build evaluation input: %w", err)
				}
				inputFailure = &policyapi.Failure{Code: "INPUT", Message: "Policy input facts are unavailable or invalid."}
			}
		}
		limit := int64(inputs.MaxDocumentBytes)
		if s.deps.Runtime != nil {
			limit = s.deps.Runtime.InputLimit()
		}
		if inputFailure == nil {
			if int64(len(input)) > limit {
				inputFailure = &policyapi.Failure{Code: "LIMIT", Message: "Policy input exceeds its configured byte limit."}
			} else if inputs.ValidateBounded(string(req.Type), input, limit) != nil {
				inputFailure = &policyapi.Failure{Code: "INPUT", Message: "Policy input does not match its typed contract."}
			}
		}
		if inputFailure == nil {
			input = bytes.Clone(input)
		} else {
			input = nil
		}
		seen, literals, unseen := policyView(req.Type, input)
		inputFailure = cmp.Or(inputFailure, unseen)
		receipts := make([]policyapi.Receipt, len(rows))
		requests := make([]rego.Request, len(rows))
		for i, row := range rows {
			receipts[i] = policyapi.Receipt{
				ID:            kernel.NewULID(),
				Policy:        row.ID,
				PolicyName:    row.Name,
				PolicyVersion: row.Version,
				Type:          req.Type,
				Engine:        string(row.Engine),
				CreatedAt:     s.deps.Now(),
			}
			requests[i] = rego.Request{Policy: rego.Policy{Type: row.Type, Engine: row.Engine, Body: row.Body}, Input: seen}
		}
		results, documents := s.evaluatePrograms(ctx, req.Type, requests, inputFailure)
		for i, result := range results {
			receipts[i].Decision = result.Result.Decision
			if inputFailure != nil {
				failure := *inputFailure
				receipts[i].Failure = &failure
			} else if result.Err != nil {
				receipts[i].Failure = executionFailure(result.Err)
			}
		}
		out = combineDecisions(req.Type, receipts)
		if req.Type == policyapi.Notification {
			restoreEvidence(literals, out.Receipts, results)
			for i := range documents {
				documents[i] = input
			}
		}
		if s.deps.Sampling != nil {
			records := make([]sampling.Evaluation, len(out.Receipts))
			for i, receipt := range out.Receipts {
				records[i] = sampling.Evaluation{
					Receipt:        receipt,
					Body:           rows[i].Body,
					Input:          documents[i],
					Print:          results[i].Result.Print,
					PrintTruncated: results[i].Result.PrintTruncated,
				}
			}
			linked, err := s.deps.Sampling.Record(ctx, req, space, records)
			if err != nil {
				return fmt.Errorf("policies: retain evaluated evidence: %w", err)
			}
			for i := range out.Receipts {
				if id, ok := linked[out.Receipts[i].ID]; ok {
					out.Receipts[i].SampleEvaluation = &id
				}
			}
		}
		for i, receipt := range out.Receipts {
			if s.metrics != nil {
				tx.AfterCommit(ctx, func(ctx context.Context) {
					s.metrics.Evaluated(ctx, req.Type, receipt.Outcome, results[i].Started, results[i].Took)
				})
			}
			if receipt.Sample {
				out.Samples = append(
					out.Samples,
					policyapi.SampleRequest{
						Receipt:        copyReceipt(receipt),
						Body:           rows[i].Body,
						Input:          bytes.Clone(documents[i]),
						Print:          results[i].Result.Print,
						PrintTruncated: results[i].Result.PrintTruncated,
					},
				)
			}
			if err := s.evaluated(ctx, req, space, receipt); err != nil {
				return err
			}
		}
		return s.failures(ctx, req, space, out)
	})
	if err != nil {
		return policyapi.Evaluation{}, fmt.Errorf("policies: evaluate: %w", err)
	}
	return out, nil
}

// policyView is input as a policy of type t sees it. What a notification
// policy writes is rendered as templates, so it sees the event's own text as
// text that opens none.
func policyView(t policyapi.Type, input json.RawMessage) (json.RawMessage, expr.Literals, *policyapi.Failure) {
	if t != policyapi.Notification || input == nil {
		return input, expr.Literals{}, nil
	}
	seen, literals, err := expr.Literal(input)
	if err != nil {
		return nil, literals, &policyapi.Failure{Code: "INPUT", Message: "Policy input holds text that can't be kept apart from a template."}
	}
	return seen, literals, nil
}

// restoreEvidence gives what people read of a notification evaluation the
// event's own text.
func restoreEvidence(literals expr.Literals, receipts []policyapi.Receipt, results []rego.Outcome) {
	for i := range receipts {
		receipts[i].Decision = json.RawMessage(literals.Restore(string(receipts[i].Decision)))
		results[i].Result.Print = literals.Restore(results[i].Result.Print)
	}
}

func copyReceipt(r policyapi.Receipt) policyapi.Receipt {
	r.Decision = bytes.Clone(r.Decision)
	r.Flags = slices.Clone(r.Flags)
	r.ResetFlags = slices.Clone(r.ResetFlags)
	if r.Failure != nil {
		failure := *r.Failure
		r.Failure = &failure
	}
	return r
}

func checkEvaluation(req policyapi.EvaluationRequest) error {
	if req.Account.IsZero() || req.Target.ID.IsZero() || req.Run != nil && req.Run.IsZero() {
		return fmt.Errorf("%w: account and target identities are required", policyapi.ErrTarget)
	}
	if req.Input != nil && req.BuildInput != nil {
		return fmt.Errorf("%w: choose input or input builder", policyapi.ErrInput)
	}
	switch req.Type {
	case policyapi.Login:
		if req.Target.Kind == policyapi.SpaceTarget && req.Target.ID == req.Account.ULID {
			return nil
		}
	case policyapi.Notification:
		if req.Target.Kind == policyapi.SpaceTarget {
			return nil
		}
	case policyapi.Plan, policyapi.Approval, policyapi.Push, policyapi.Trigger, policyapi.Task, policyapi.Initialization:
		if req.Target.Kind == policyapi.StackTarget || req.Target.Kind == policyapi.ModuleTarget && moduleEvaluated(req.Type) {
			return nil
		}
	}
	return fmt.Errorf("%w: %s on %s is unavailable", policyapi.ErrTarget, req.Type, req.Target.Kind)
}

// moduleEvaluated reports whether policies of type t evaluate on a module.
func moduleEvaluated(t policyapi.Type) bool {
	switch t { //nolint:exhaustive // every other type evaluates on no module
	case policyapi.Push, policyapi.Trigger, policyapi.Plan, policyapi.Approval, policyapi.Initialization:
		return true
	default:
		return false
	}
}

func (s *Service) selectPolicies(ctx context.Context, req policyapi.EvaluationRequest) ([]Policy, kernel.ULID, error) {
	if req.Target.Kind == policyapi.ModuleTarget {
		return s.modulePolicies(ctx, req)
	}
	space := req.Target.ID
	var stack *kernel.ULID
	names := []string{}
	if req.Target.Kind == policyapi.StackTarget {
		stack = &req.Target.ID
		if err := s.deps.Stacks.Hold(ctx, req.Account, *stack); err != nil {
			return nil, kernel.ULID{}, fmt.Errorf("policies: hold evaluation stack: %w", err)
		}
		st, err := s.deps.Stacks.Get(ctx, req.Account, *stack)
		if err != nil {
			return nil, kernel.ULID{}, fmt.Errorf("policies: read evaluation stack: %w", err)
		}
		space = st.Space
		labels, err := s.deps.Stacks.Labels(ctx, req.Account, []kernel.ULID{*stack})
		if err != nil {
			return nil, kernel.ULID{}, fmt.Errorf("policies: read evaluation labels: %w", err)
		}
		names = append(names, autoPrefix+"*")
		for _, label := range labels[*stack] {
			names = append(names, autoPrefix+label)
		}
	}
	// Access locks a moved subtree. This hold therefore fences ancestor moves
	// and inheritance changes before reading the current tree.
	if err := s.deps.Spaces.Hold(ctx, req.Account, space); err != nil {
		return nil, kernel.ULID{}, fmt.Errorf("policies: hold evaluation space: %w", err)
	}
	tree, err := s.deps.Spaces.Tree(ctx, req.Account)
	if err != nil {
		return nil, kernel.ULID{}, fmt.Errorf("policies: read evaluation reach: %w", err)
	}
	sources := []kernel.ULID{}
	for _, node := range tree {
		if reachable(tree, space, node.ID) {
			sources = append(sources, node.ID)
		}
	}
	rows, err := s.deps.Store.Effective(ctx, req.Account, rego.Type(req.Type), sources, stack, names)
	if err != nil {
		return nil, kernel.ULID{}, fmt.Errorf("policies: effective evaluation selection: %w", err)
	}
	return rows, space, nil
}

func (s *Service) evaluatePrograms(ctx context.Context, kind policyapi.Type, requests []rego.Request, inputFailure *policyapi.Failure) ([]rego.Outcome, []json.RawMessage) {
	documents := make([]json.RawMessage, len(requests))
	for i, request := range requests {
		documents[i] = request.Input
	}
	if inputFailure != nil {
		return make([]rego.Outcome, len(requests)), documents
	}
	if s.deps.Runtime == nil {
		out := make([]rego.Outcome, len(requests))
		for i := range out {
			out[i].Err = errRuntime
		}
		return out, documents
	}
	if kind != policyapi.Login {
		return s.deps.Runtime.EvaluateAll(ctx, requests), documents
	}
	current := requests[0].Input
	results := s.deps.Runtime.EvaluateSequence(ctx, requests, func(i int, result rego.Outcome) (json.RawMessage, error) {
		documents[i] = current
		if result.Err != nil {
			return current, nil
		}
		next, err := rewriteLoginTeams(current, result.Result.Decision)
		if err != nil {
			return nil, err
		}
		current = next
		return current, nil
	})
	return results, documents
}

var errRuntime = errors.New("policy runtime unavailable")

func executionFailure(err error) *policyapi.Failure {
	code, message := "EXECUTION", "Policy evaluation failed."
	var compile *rego.CompileError
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		code, message = "TIMEOUT", "Policy evaluation timed out."
	case errors.Is(err, context.Canceled):
		code, message = "CANCELED", "Policy evaluation was canceled."
	case errors.Is(err, rego.ErrInput):
		code, message = "INPUT", "Policy input is invalid."
	case errors.Is(err, rego.ErrResult):
		code, message = "RESULT", "Policy returned an invalid decision."
	case errors.Is(err, rego.ErrLimit):
		code, message = "LIMIT", "Policy execution exceeded its limit."
	case errors.As(err, &compile), errors.Is(err, rego.ErrPolicy):
		code, message = "COMPILE", "Policy could not be compiled."
	case errors.Is(err, errRuntime):
		code, message = "RUNTIME", "Policy runtime is unavailable."
	}
	return &policyapi.Failure{Code: code, Message: message}
}

func rewriteLoginTeams(raw, decision json.RawMessage) (json.RawMessage, error) {
	var d inputs.LoginDecision
	if err := json.Unmarshal(decision, &d); err != nil {
		return nil, rego.ErrResult
	}
	teams, _ := d.Team.Get()
	if len(teams) == 0 {
		return raw, nil
	}
	var input inputs.LoginInput
	if err := json.Unmarshal(raw, &input); err != nil {
		return nil, rego.ErrInput
	}
	session, present := input.Session.Get()
	if !present {
		return raw, nil
	}
	session.Teams = inputs.Value(teams)
	input.Session = inputs.Value(session)
	next, err := json.Marshal(input)
	if err != nil {
		return nil, fmt.Errorf("rewrite login policy teams: %w", err)
	}
	return next, nil
}

func combineDecisions(kind policyapi.Type, receipts []policyapi.Receipt) policyapi.Evaluation {
	switch kind {
	case policyapi.Plan:
		return combine.Plan(receipts)
	case policyapi.Approval:
		return combine.Approval(receipts)
	case policyapi.Push:
		return combine.Push(receipts)
	case policyapi.Trigger:
		return combine.Trigger(receipts)
	case policyapi.Login:
		return combine.Login(receipts)
	case policyapi.Notification:
		return combine.Notification(receipts)
	default:
		return combine.Negative(kind, receipts)
	}
}

func (s *Service) evaluated(ctx context.Context, req policyapi.EvaluationRequest, space kernel.ULID, receipt policyapi.Receipt) error {
	doc, err := json.Marshal(
		policyapi.Evaluated{
			Evaluation:    receipt.ID,
			Policy:        receipt.Policy,
			PolicyVersion: receipt.PolicyVersion,
			Type:          receipt.Type,
			Engine:        receipt.Engine,
			Outcome:       receipt.Outcome,
			Target:        req.Target,
			Run:           req.Run,
			Failure:       receipt.Failure,
		},
	)
	if err != nil {
		return fmt.Errorf("policies: encode evaluation event: %w", err)
	}
	_, err = s.deps.Events.Append(
		ctx,
		outbox.Event{
			Account:       req.Account.ULID,
			ID:            receipt.ID,
			Kind:          policyapi.EvaluatedKind,
			SchemaVersion: policyapi.EvaluationEventVersion,
			Space:         space.String(),
			Subject:       outbox.Subject{Kind: "policy_evaluation", ID: receipt.ID.String()},
			Sequence:      1,
			Document:      doc,
			OccurredAt:    s.deps.Now(),
		},
	)
	if err != nil {
		return fmt.Errorf("policies: append evaluation event: %w", err)
	}
	return nil
}

// failures reports each failure of out as an internal error: one per policy
// that failed, and one per conflict between policies that each succeeded.
func (s *Service) failures(ctx context.Context, req policyapi.EvaluationRequest, space kernel.ULID, out policyapi.Evaluation) error {
	conflicts := slices.Clone(out.Failures)
	for _, r := range out.Receipts {
		if r.Failure == nil {
			continue
		}
		if i := slices.Index(conflicts, *r.Failure); i >= 0 {
			conflicts = slices.Delete(conflicts, i, i+1)
		}
		if err := s.report(ctx, req, space, &r, r.ID, *r.Failure); err != nil {
			return err
		}
	}
	for _, failure := range conflicts {
		if err := s.report(ctx, req, space, nil, out.Receipts[0].ID, failure); err != nil {
			return err
		}
	}
	return nil
}

// report appends failure of req's evaluation as an internal error of the
// stack or module it was for, or else of the policy r that failed.
//
// ref: report 19 § "Which space's policies run"
func (s *Service) report(ctx context.Context, req policyapi.EvaluationRequest, space kernel.ULID, r *policyapi.Receipt, evaluation kernel.ULID, failure policyapi.Failure) error {
	doc := internalerror.Document{
		Error: fmt.Sprintf("The account's %s policies could not be combined.", req.Type), Message: failure.Message,
		Code: "policy." + strings.ToLower(failure.Code), Cause: internalerror.Policy, Run: req.Run, Evaluation: &evaluation,
	}
	if r != nil {
		doc.Error = fmt.Sprintf("The %s policy %q failed.", req.Type, r.PolicyName)
		doc.Component = internalerror.Component{Kind: internalerror.PolicyComponent, ID: r.Policy}
	}
	switch req.Target.Kind { //nolint:exhaustive // another target names no component of its own
	case policyapi.StackTarget:
		doc.Component = internalerror.Component{Kind: internalerror.Stack, ID: req.Target.ID}
	case policyapi.ModuleTarget:
		doc.Component = internalerror.Component{Kind: internalerror.Module, ID: req.Target.ID}
	}
	if req.Type == policyapi.Notification {
		doc.Cause = internalerror.NotificationPolicy
	}
	//nolint:wrapcheck // names the failure
	return internalerror.Append(ctx, s.deps.Events, internalerror.Report{Account: req.Account, Space: space, At: s.deps.Now(), Document: doc})
}
