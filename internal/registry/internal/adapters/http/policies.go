package http

import (
	"context"
	"slices"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// policies fills v's attachedPolicies with the policies attached to m
// that p may read and that are in effect.
func (s Server) policies(ctx context.Context, p kernel.Principal, m port.Module, v *api.Module) error {
	if s.attached.Policies == nil {
		return nil
	}
	module, as, err := s.svc.Policies(ctx, p.AccountID, m)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	attached, err := s.attached.Policies.AttachedPolicies(ctx, p, module, as)
	if err != nil {
		return err //nolint:wrapcheck // the policies domain names the read
	}
	for _, a := range attached {
		labels := slices.Clone(a.Labels)
		if labels == nil {
			labels = []string{}
		}
		records := make([]api.PolicyEvaluationRecord, 0, len(a.Evaluations))
		for _, e := range a.Evaluations {
			records = append(records, api.PolicyEvaluationRecord{Key: e.ID.String(), Outcome: e.Outcome, Timestamp: unix(e.At.Unix())})
		}
		v.AttachedPolicies = append(v.AttachedPolicies, api.StackPolicyAttachment{
			Id: a.Attachment.ID.String(), PolicyId: a.Attachment.Policy.String(), PolicyName: a.Name,
			PolicyBody: a.Body, PolicyLabels: labels, PolicyType: api.PolicyType(a.Type),
			IsAutoattached: a.Attachment.Auto, EvaluationRecords: records,
			PolicyTemplateSlug: a.TemplateSlug,
		})
	}
	return nil
}
