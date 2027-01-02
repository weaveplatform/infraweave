package policy

import (
	"context"
	"encoding/json"
	"slices"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/policies/core/inputbuilder"
)

var _ accessapi.LoginEvaluator = (*Service)(nil)

// EvaluateLogin retains the policy owner's selection, ordering, limits and
// evidence transaction. Access owns admission and account-qualified grants.
func (s *Service) EvaluateLogin(ctx context.Context, request accessapi.LoginRequest) (accessapi.LoginEvaluation, error) {
	evaluation, err := s.Evaluate(ctx, policyapi.EvaluationRequest{
		Account: request.Account, Type: policyapi.Login,
		Target: policyapi.Target{Kind: policyapi.SpaceTarget, ID: request.Account.ULID},
		BuildInput: func(ctx context.Context) (json.RawMessage, error) {
			return inputbuilder.Builder{}.BuildLoginInput(ctx, request)
		},
	})
	if err != nil {
		return accessapi.LoginEvaluation{}, err //nolint:wrapcheck // the evaluator names the operation
	}
	out := accessapi.LoginEvaluation{HasPolicies: evaluation.HasPolicies}
	if decision := evaluation.Login; decision != nil {
		out.Allow, out.Admin, out.Message = decision.Allow, decision.Admin, decision.Message
		out.Teams = slices.Clone(decision.Teams)
		out.Roles = make(map[string][]string, len(decision.Roles))
		for space, roles := range decision.Roles {
			out.Roles[space] = slices.Clone(roles)
		}
		out.SpaceAdmin = slices.Clone(decision.SpaceAdmin)
		out.SpaceWrite = slices.Clone(decision.SpaceWrite)
		out.SpaceRead = slices.Clone(decision.SpaceRead)
	}
	return out, nil
}
