package policytrigger

import (
	"context"
	"encoding/json"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// targetFailure is the code of the failure a policy has when a stack it
// names cannot be triggered.
const targetFailure = "TARGET"

func (s *Service) directives(ctx context.Context, account kernel.AccountID, result *policyapi.Evaluation, targets map[string]stacksapi.Settings, tree []accessapi.SpaceNode) error {
	ids := make([]kernel.ULID, 0, len(result.Receipts))
	for _, receipt := range result.Receipts {
		ids = append(ids, receipt.Policy)
	}
	identities, err := s.d.Identities.Identities(ctx, account, ids)
	if err != nil {
		return err //nolint:wrapcheck // the policy owner names the live metadata read
	}
	nodes := make(map[kernel.ULID]accessapi.SpaceNode, len(tree))
	for _, node := range tree {
		nodes[node.ID] = node
	}
	fatal := false
	for i := range result.Receipts {
		receipt := &result.Receipts[i]
		identity, found := identities[receipt.Policy]
		if !found || identity.Space.IsZero() || identity.Type != policyapi.Trigger || identity.Version != receipt.PolicyVersion {
			return kernel.ErrUnavailable
		}
		if receipt.Failure != nil {
			continue
		}
		var directive struct {
			Trigger  []string `json:"trigger"`
			Priority string   `json:"priority"`
		}
		if json.Unmarshal(receipt.Decision, &directive) != nil {
			return kernel.ErrUnavailable
		}
		for _, name := range directive.Trigger {
			target, exists := targets[name]
			if !exists || !eligibleTarget(target) || !reaches(identity.Space, target.Space, nodes) {
				receipt.Failure = &policyapi.Failure{Code: targetFailure, Message: "A trigger target is unavailable or outside the policy's reach."}
				receipt.Outcome, receipt.Flags, receipt.ResetFlags = policyapi.Ignore, []string{"policy.internal_error"}, []string{}
				fatal = true
				break
			}
		}
		for _, failure := range result.Failures {
			if failure.Code == "PRIORITY_CONFLICT" && directive.Priority != "" && receipt.Failure == nil {
				copy := failure
				receipt.Failure = &copy
			}
		}
	}
	if fatal {
		result.Outcome, result.Trigger.Targets = policyapi.Ignore, []string{}
	}
	return nil
}

// These are committed owner refusals, rather than transient storage errors.
// Checking the locked snapshot before any creation allows their evidence and
// job completion to commit without partially creating the other targets.
func eligibleTarget(target stacksapi.Settings) bool {
	return target.TrackedCommit != nil && target.TrackedCommit.Hash != "" &&
		!target.Disabled && !target.Deleting && !target.VCSDetached &&
		(target.Lock == nil || target.Lock.Holder == "")
}

func reaches(ancestor, target kernel.ULID, nodes map[kernel.ULID]accessapi.SpaceNode) bool {
	for left := len(nodes); left > 0 && !target.IsZero(); left-- {
		if target == ancestor {
			return true
		}
		node, found := nodes[target]
		if !found || !node.Inherit {
			return false
		}
		target = node.Parent
	}
	return false
}
