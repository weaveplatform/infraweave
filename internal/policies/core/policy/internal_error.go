package policy

import (
	"context"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
)

// Record appends e as an internal error event on its target module.
func (s *Service) Record(ctx context.Context, account kernel.AccountID, e policyapi.InternalError) error {
	if !tx.In(ctx) {
		return outbox.ErrNoTransaction
	}
	if e.Target.Kind != policyapi.ModuleTarget || s.modules == nil {
		return fmt.Errorf("%w: an internal error on %s", policyapi.ErrTarget, e.Target.Kind)
	}
	m, err := s.modules.TargetByID(ctx, account, e.Target.ID)
	if err != nil {
		return fmt.Errorf("policies: read the internal error's module: %w", err)
	}
	return s.report(ctx, policyapi.EvaluationRequest{Account: account, Type: e.Type, Target: e.Target, Run: e.Run}, m.Space, nil, e.Evaluation, e.Failure)
}
