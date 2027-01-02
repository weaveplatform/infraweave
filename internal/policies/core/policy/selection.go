package policy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/rego"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
)

var _ policyapi.Selection = (*Service)(nil)

// HasPolicies shares evaluation's current reach/label selector, then releases
// its holds before a caller makes optional provider reads outside the database.
// A module target selects the policies attached to the module, for each type
// that attaches to one.
func (s *Service) HasPolicies(ctx context.Context, request policyapi.SelectionRequest) (bool, error) {
	req := policyapi.EvaluationRequest{Account: request.Account, Type: request.Type, Target: request.Target}
	if err := checkSelection(req); err != nil {
		return false, err
	}
	found := false
	err := tx.Do(ctx, s.deps.DB, tx.Options{}, func(ctx context.Context) error {
		if req.Target.Kind == policyapi.ModuleTarget {
			var err error
			found, err = s.moduleHasPolicies(ctx, req)
			return err
		}
		rows, _, err := s.selectPolicies(ctx, req)
		if err != nil {
			return err
		}
		found = len(rows) > 0
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("policies: effective presence: %w", err)
	}
	return found, nil
}

// checkSelection admits what checkEvaluation admits, and a module target
// for each type that attaches to a module.
func checkSelection(req policyapi.EvaluationRequest) error {
	if req.Target.Kind == policyapi.ModuleTarget && !req.Account.IsZero() && !req.Target.ID.IsZero() &&
		moduleAttachable(rego.Type(req.Type)) {
		return nil
	}
	return checkEvaluation(req)
}

// moduleHasPolicies reports whether a policy of req's type is attached to
// req's module and in effect there; a module the registry lacks has none.
func (s *Service) moduleHasPolicies(ctx context.Context, req policyapi.EvaluationRequest) (bool, error) {
	rows, _, err := s.modulePolicies(ctx, req)
	return len(rows) > 0, err
}

// modulePolicies selects the policies of req's type attached to req's
// module and in effect there, by ID, and answers the module's space; a
// module the registry lacks has none.
func (s *Service) modulePolicies(ctx context.Context, req policyapi.EvaluationRequest) ([]Policy, kernel.ULID, error) {
	if s.modules == nil {
		return nil, kernel.ULID{}, fmt.Errorf("%w: no module is bound", policyapi.ErrTarget)
	}
	m, err := s.modules.TargetByID(ctx, req.Account, req.Target.ID)
	if errors.Is(err, policyapi.ErrNoModule) {
		return nil, kernel.ULID{}, nil
	} else if err != nil {
		return nil, kernel.ULID{}, fmt.Errorf("policies: read selection module: %w", err)
	}
	if err := s.deps.Spaces.Hold(ctx, req.Account, m.Space); err != nil {
		return nil, kernel.ULID{}, fmt.Errorf("policies: hold selection space: %w", err)
	}
	attached, err := s.modules.ModulePolicies(ctx, req.Account, m.ID)
	if err != nil {
		return nil, kernel.ULID{}, fmt.Errorf("policies: read module policies: %w", err)
	}
	if len(attached) == 0 {
		return nil, m.Space, nil
	}
	ids := make([]kernel.ULID, len(attached))
	for i, a := range attached {
		ids[i] = a.Policy
	}
	rows, err := s.deps.Store.ByIDs(ctx, req.Account, ids)
	if err != nil {
		return nil, kernel.ULID{}, err //nolint:wrapcheck // the store names the read
	}
	tree, err := s.deps.Spaces.Tree(ctx, req.Account)
	if err != nil {
		return nil, kernel.ULID{}, fmt.Errorf("policies: read selection reach: %w", err)
	}
	var out []Policy
	for _, a := range attached {
		row, ok := rows[a.Policy]
		if ok && row.Type == rego.Type(req.Type) && reachable(tree, m.Space, row.Space) &&
			(!a.Auto || automaticMatch(row.Labels, m.Labels)) &&
			!slices.ContainsFunc(out, func(p Policy) bool { return p.ID == row.ID }) {
			out = append(out, row)
		}
	}
	slices.SortFunc(out, func(a, b Policy) int { return strings.Compare(a.ID.String(), b.ID.String()) })
	return out, m.Space, nil
}
