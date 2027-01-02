package policy

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

var (
	_ policyapi.ModuleChanges    = (*Service)(nil)
	_ policyapi.ModulePolicyView = ModuleView{}
)

// ModuleView is the service as the registry's policyapi.ModulePolicyView.
type ModuleView struct{ s *Service }

// ModuleView is the service as a policyapi.ModulePolicyView.
func (s *Service) ModuleView() ModuleView { return ModuleView{s} }

// autoattachModules brings p's automatic attachments to modules in line
// with its labels, space and type, as autoattach does for stacks, under
// the account lock in p's transaction, and reports whether it changed
// any. An attachment made by hand stays.
func (s *Service) autoattachModules(ctx context.Context, p Policy) (bool, error) {
	if s.modules == nil {
		return false, nil
	}
	want := map[kernel.ULID]bool{}
	names, all := automaticLabels(p.Labels)
	if moduleAttachable(p.Type) && (all || len(names) > 0) {
		tree, err := s.deps.Spaces.Tree(ctx, p.Account)
		if err != nil {
			return false, fmt.Errorf("policies: read automatic reach: %w", err)
		}
		modules, err := s.modules.Labelled(ctx, p.Account, reached(tree, p.Space))
		if err != nil {
			return false, fmt.Errorf("policies: find automatic modules: %w", err)
		}
		for _, m := range modules {
			if automaticMatch(p.Labels, m.Labels) {
				want[m.ID] = true
			}
		}
	}
	have, err := s.modules.PolicyAttachments(ctx, p.Account, p.ID)
	if err != nil {
		return false, fmt.Errorf("policies: read module attachments: %w", err)
	}
	changed := false
	for _, a := range have {
		if a.Auto && !want[a.Module] {
			if _, _, err := s.modules.DetachPolicy(ctx, p.Account, a.ID); err != nil {
				return false, fmt.Errorf("policies: detach automatic module: %w", err)
			}
			changed = true
		}
		delete(want, a.Module)
	}
	for _, id := range slices.SortedFunc(maps.Keys(want), byID) {
		if err := s.modules.AttachPolicy(ctx, policyapi.ModulePolicyAttachment{
			Account: p.Account, ID: kernel.NewULID(), Module: id, Policy: p.ID, Auto: true,
			CreatedAt: s.deps.Now(),
		}); err != nil {
			return false, fmt.Errorf("policies: attach automatic module: %w", err)
		}
		changed = true
	}
	return changed, nil
}

// ModuleChanged reconciles every policy whose automatic attachments acct's
// module id may gain or lose, as StackChanged does for a stack, in the
// registry's transaction, so the attachments match the module when the
// module's write commits.
func (s *Service) ModuleChanged(ctx context.Context, acct kernel.AccountID, id kernel.ULID) error {
	if s.modules == nil {
		return nil
	}
	return tx.Do(ctx, s.deps.DB, tx.Options{}, func(ctx context.Context) error { //nolint:wrapcheck // every transaction step names its failure
		if err := s.deps.Store.LockAutoattach(ctx, acct); err != nil {
			return err //nolint:wrapcheck // the store names the lock
		}
		m, err := s.modules.TargetByID(ctx, acct, id)
		if errors.Is(err, policyapi.ErrNoModule) {
			return nil
		} else if err != nil {
			return fmt.Errorf("policies: read changed module: %w", err)
		}
		tree, err := s.deps.Spaces.Tree(ctx, acct)
		if err != nil {
			return fmt.Errorf("policies: changed module reach: %w", err)
		}
		var sources []kernel.ULID
		for _, n := range tree {
			if reachable(tree, m.Space, n.ID) {
				sources = append(sources, n.ID)
			}
		}
		names := []string{autoPrefix + "*"}
		for _, l := range m.Labels {
			names = append(names, autoPrefix+l)
		}
		matched, err := s.deps.Store.Labelled(ctx, acct, sources, names)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		have, err := s.modules.ModulePolicies(ctx, acct, id)
		if err != nil {
			return fmt.Errorf("policies: read changed module's policies: %w", err)
		}
		ids := map[kernel.ULID]bool{}
		for _, row := range matched {
			ids[row.ID] = true
		}
		for _, a := range have {
			ids[a.Policy] = true
		}
		for _, policy := range slices.SortedFunc(maps.Keys(ids), byID) {
			if err := s.reconcilePolicy(ctx, acct, policy); err != nil {
				return err
			}
		}
		return nil
	})
}

// PreviewTarget is a stack or, when Module is set, a module an
// autoattach label would reach.
type PreviewTarget struct {
	stacksapi.AttachmentTarget
	Module bool
}

// AttachmentPreview counts every stack and module a label reaches, with
// the stacks' sample followed by the modules', at most previewSample in
// all.
type AttachmentPreview struct {
	Count  int64
	Sample []PreviewTarget
}

// previewSample bounds the targets a preview answers, as the stacks
// domain bounds its sample.
const previewSample = 100

// previewModules adds to out the modules of acct in spaces that names, or
// all when all is set, reach.
func (s *Service) previewModules(ctx context.Context, acct kernel.AccountID, spaces []kernel.ULID, names []string, all bool, out *AttachmentPreview) error {
	if s.modules == nil || !all && len(names) == 0 {
		return nil
	}
	modules, err := s.modules.Labelled(ctx, acct, spaces)
	if err != nil {
		return fmt.Errorf("policies: preview modules: %w", err)
	}
	slices.SortStableFunc(modules, func(a, b policyapi.Module) int { return strings.Compare(a.Slug, b.Slug) })
	for _, m := range modules {
		if !all && !slices.ContainsFunc(names, func(n string) bool { return slices.Contains(m.Labels, n) }) {
			continue
		}
		out.Count++
		if len(out.Sample) < previewSample {
			out.Sample = append(out.Sample, PreviewTarget{
				AttachmentTarget: stacksapi.AttachmentTarget{Stack: moduleStack(acct, m), Labels: m.Labels},
				Module:           true,
			})
		}
	}
	return nil
}

// AttachedPolicies reads the policies as attach to module that p may read
// and that are in effect, by name and then ID.
func (v ModuleView) AttachedPolicies(ctx context.Context, p kernel.Principal, module policyapi.Module, as []policyapi.ModulePolicyAttachment) ([]policyapi.AttachedPolicy, error) {
	s := v.s
	out := []policyapi.AttachedPolicy{}
	if len(as) == 0 {
		return out, nil
	}
	ids := make([]kernel.ULID, len(as))
	for i, a := range as {
		ids[i] = a.Policy
	}
	rows, err := s.deps.Store.ByIDs(ctx, p.AccountID, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	read, err := s.deps.Authz.Reachable(ctx, p, accessapi.ActionSpaceRead)
	if err != nil {
		return nil, fmt.Errorf("policies: readable module projections: %w", err)
	}
	tree, err := s.deps.Spaces.Tree(ctx, p.AccountID)
	if err != nil {
		return nil, fmt.Errorf("policies: read effective reach: %w", err)
	}
	for _, a := range as {
		row, ok := rows[a.Policy]
		if !ok || !slices.Contains(read, row.Space) || !moduleEffective(tree, row, a, module) {
			continue
		}
		out = append(out, policyapi.AttachedPolicy{
			Attachment: a, Name: row.Name, Type: string(row.Type), Body: row.Body,
			Labels: slices.Clone(row.Labels), TemplateSlug: row.TemplateSlug(),
		})
	}
	projection, err := s.ProjectionEvidence(ctx, p, ids, &module.ID, false)
	if err != nil {
		return nil, err
	}
	for i := range out {
		for _, record := range projection.Records[out[i].Attachment.Policy] {
			out[i].Evaluations = append(out[i].Evaluations, policyapi.EvaluationRecord{ID: record.ID, Outcome: record.Outcome, At: record.At})
		}
	}
	slices.SortFunc(out, func(a, b policyapi.AttachedPolicy) int {
		if c := strings.Compare(a.Name, b.Name); c != 0 {
			return c
		}
		return byID(a.Attachment.Policy, b.Attachment.Policy)
	})
	return out, nil
}
