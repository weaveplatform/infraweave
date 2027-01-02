package policy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/rego"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Attachment is one effective policy/stack relation, with its own identity.
// Module is set in Stack's place for a module's attachment.
type Attachment struct {
	Account                   kernel.AccountID
	ID, Policy, Stack, Module kernel.ULID
	Autoattached              bool
	CreatedAt                 time.Time
}

var stackTypes = []rego.Type{rego.Approval, rego.Push, rego.Initialization, rego.Plan, rego.Task, rego.Trigger}

func attachable(kind rego.Type) bool { return slices.Contains(stackTypes, kind) }

func (s *Service) action(ctx context.Context, p kernel.Principal, action accessapi.Action, space kernel.ULID) error {
	ok, err := s.deps.Authz.Authorize(ctx, p, action, space)
	if err != nil {
		return fmt.Errorf("policies: authorize %s: %w", action, err)
	}
	if !ok {
		return &Denied{Action: action}
	}
	return nil
}

func (s *Service) readable(ctx context.Context, p kernel.Principal, space kernel.ULID, kind, id string) error {
	ok, err := s.deps.Authz.Authorize(ctx, p, accessapi.ActionSpaceRead, space)
	if err != nil {
		return fmt.Errorf("policies: authorize read: %w", err)
	}
	if !ok {
		return &Missing{Kind: kind, ID: id}
	}
	return nil
}

func (s *Service) locked(ctx context.Context, acct kernel.AccountID, id string) (Policy, error) {
	parsed, err := kernel.ParseULID(id)
	if err != nil {
		return Policy{}, &Missing{Kind: "policy", ID: id}
	}
	p, err := s.deps.Store.Get(ctx, acct, parsed, true)
	if errors.Is(err, ErrNotFound) {
		return Policy{}, &Missing{Kind: "policy", ID: id}
	}
	return p, err //nolint:wrapcheck // the store names the read
}

func (s *Service) attachment(ctx context.Context, acct kernel.AccountID, id string) (Attachment, error) {
	parsed, err := kernel.ParseULID(id)
	if err != nil {
		return Attachment{}, &Missing{Kind: "policy attachment", ID: id}
	}
	a, err := s.deps.Store.Attachment(ctx, acct, parsed)
	if errors.Is(err, ErrNotFound) && s.modules != nil {
		m, ok, err := s.modules.PolicyAttachment(ctx, acct, parsed)
		switch {
		case err != nil:
			return Attachment{}, fmt.Errorf("policies: read module attachment: %w", err)
		case ok:
			return moduleAttachment(m), nil
		}
	}
	if errors.Is(err, ErrNotFound) {
		return Attachment{}, &Missing{Kind: "policy attachment", ID: id}
	}
	return a, err //nolint:wrapcheck // the store names the read
}

func (s *Service) stack(ctx context.Context, acct kernel.AccountID, slug string, hold bool) (stacksapi.Stack, error) {
	st, err := s.deps.Stacks.BySlug(ctx, acct, slug)
	if errors.Is(err, stacksapi.ErrNotFound) {
		return st, &Missing{Kind: "stack", ID: slug}
	}
	if err != nil {
		return st, fmt.Errorf("policies: read stack: %w", err)
	}
	if hold {
		if err := s.deps.Stacks.Hold(ctx, acct, st.ID); err != nil {
			if errors.Is(err, stacksapi.ErrNotFound) {
				return st, &Missing{Kind: "stack", ID: slug}
			}
			return st, fmt.Errorf("policies: hold stack: %w", err)
		}
		// A move between the slug lookup and hold must not leave a stale space.
		st, err = s.deps.Stacks.Get(ctx, acct, st.ID)
		if err != nil {
			if errors.Is(err, stacksapi.ErrNotFound) {
				return st, &Missing{Kind: "stack", ID: slug}
			}
			return st, fmt.Errorf("policies: read held stack: %w", err)
		}
	}
	return st, nil
}

func reachable(nodes []accessapi.SpaceNode, space, ancestor kernel.ULID) bool {
	byID := make(map[kernel.ULID]accessapi.SpaceNode, len(nodes))
	for _, n := range nodes {
		byID[n.ID] = n
	}
	for visited := 0; visited <= len(nodes); visited++ {
		if space == ancestor {
			return true
		}
		n := byID[space]
		if !n.Inherit || n.Parent.IsZero() {
			return false
		}
		space = n.Parent
	}
	return false
}

// Attach makes one readable policy explicit on a stack in its inherited reach.
func (s *Service) Attach(ctx context.Context, p kernel.Principal, policy, stack string) (Attachment, stacksapi.Stack, error) {
	var a Attachment
	var st stacksapi.Stack
	err := tx.Do(ctx, s.deps.DB, tx.Options{}, func(ctx context.Context) error {
		if err := s.deps.Store.LockAutoattach(ctx, p.AccountID); err != nil {
			return err //nolint:wrapcheck // the store names the lock
		}
		row, err := s.locked(ctx, p.AccountID, policy)
		if err != nil {
			return err
		}
		if err := s.readable(ctx, p, row.Space, "policy", policy); err != nil {
			return err
		}
		if !attachable(row.Type) {
			return &kernel.Invalid{
				Detail: "This policy type does not attach to stacks.",
				Errors: []kernel.FieldError{
					{Pointer: "/policyId", Reason: kernel.ReasonRule, Message: "LOGIN and NOTIFICATION are space-scoped; INTENT policies attach to Intent projects."},
				},
			}
		}
		st, err = s.stack(ctx, p.AccountID, stack, true)
		if m, ok := errors.AsType[*Missing](err); ok && m.Kind == "stack" && s.modules != nil {
			if a, st, err = s.attachModule(ctx, p, row, stack); err != nil {
				return err
			}
			return s.attached(ctx, p, row, "MODULE", st, policyapi.ChangeAttached)
		}
		if err != nil {
			return err
		}
		if err := s.readable(ctx, p, st.Space, "stack", stack); err != nil {
			return err
		}
		if err := s.action(ctx, p, accessapi.ActionStackPolicyAttach, st.Space); err != nil {
			return err
		}
		for _, space := range []kernel.ULID{row.Space, st.Space} {
			if err := s.deps.Spaces.Hold(ctx, p.AccountID, space); err != nil {
				return fmt.Errorf("policies: hold attachment space: %w", err)
			}
		}
		tree, err := s.deps.Spaces.Tree(ctx, p.AccountID)
		if err != nil {
			return fmt.Errorf("policies: read attachment reach: %w", err)
		}
		if !reachable(tree, st.Space, row.Space) {
			return &kernel.Invalid{
				Detail: "The stack cannot reach this policy's space.",
				Errors: []kernel.FieldError{
					{Pointer: "/policyId", Reason: kernel.ReasonRule, Message: "A stack attaches policies from its own space and the ancestors it inherits."},
				},
			}
		}
		a, err = s.deps.Store.Attach(ctx, Attachment{Account: p.AccountID, ID: kernel.NewULID(), Policy: row.ID, Stack: st.ID, CreatedAt: s.deps.Now()})
		if err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.attached(ctx, p, row, "STACK", st, policyapi.ChangeAttached)
	})
	return a, st, err //nolint:wrapcheck // each transaction step names its failure
}

// attached raises the version of row, locked, which p attached to or detached
// from on, a resource of the type given, and records the change.
func (s *Service) attached(ctx context.Context, p kernel.Principal, row Policy, typ string, on stacksapi.Stack, change string) error {
	row.Version++
	row.UpdatedAt = s.deps.Now()
	if err := s.deps.Store.Update(ctx, row); err != nil {
		return err //nolint:wrapcheck // the store names the write
	}
	if err := s.changed(ctx, row, change); err != nil {
		return err
	}
	action := audit.PolicyAttach
	if change == policyapi.ChangeDetached {
		action = audit.PolicyDetach
	}
	//nolint:wrapcheck // the trail names the write
	return audit.Change(ctx, p, action, audit.Resource(typ, on.ID, on.Slug, on.Name), resource(row))
}

// PolicyAttachment reads an attachment only under its actual parent policy.
func (s *Service) PolicyAttachment(ctx context.Context, p kernel.Principal, policy, id string) (Attachment, stacksapi.Stack, error) {
	row, err := s.Get(ctx, p.AccountID, policy)
	if err != nil {
		return Attachment{}, stacksapi.Stack{}, err
	}
	a, err := s.attachment(ctx, p.AccountID, id)
	if err != nil {
		return a, stacksapi.Stack{}, err
	}
	if a.Policy != row.ID {
		return a, stacksapi.Stack{}, &Missing{Kind: "policy attachment", ID: id}
	}
	st, err := s.target(ctx, p.AccountID, a)
	if errors.Is(err, stacksapi.ErrNotFound) {
		return a, st, &Missing{Kind: "policy attachment", ID: id}
	}
	if err != nil {
		return a, st, fmt.Errorf("policies: read attached stack: %w", err)
	}
	if err := s.readable(ctx, p, st.Space, "policy attachment", id); err != nil {
		return a, st, err
	}
	if err := s.checkEffective(ctx, row, a, st); err != nil {
		return a, st, err
	}
	return a, st, nil
}

// AttachmentSpaceOf resolves mutation subjects by attachment identity and account.
func (s *Service) AttachmentSpaceOf(ctx context.Context, acct kernel.AccountID, id string) (kernel.ULID, error) {
	a, err := s.attachment(ctx, acct, id)
	var missing *Missing
	if errors.As(err, &missing) {
		return kernel.ULID{}, accessapi.ErrNoSubject
	}
	if err != nil {
		return kernel.ULID{}, err
	}
	st, err := s.target(ctx, acct, a)
	if errors.Is(err, stacksapi.ErrNotFound) {
		return kernel.ULID{}, accessapi.ErrNoSubject
	}
	return st.Space, err //nolint:wrapcheck // the stack port names the read
}

// Detach removes an explicit relation. Automatic selection is changed by labels.
func (s *Service) Detach(ctx context.Context, p kernel.Principal, id string) (Attachment, stacksapi.Stack, error) {
	a, err := s.attachment(ctx, p.AccountID, id)
	if err != nil {
		return a, stacksapi.Stack{}, err
	}
	var st stacksapi.Stack
	err = tx.Do(ctx, s.deps.DB, tx.Options{}, func(ctx context.Context) error {
		if err := s.deps.Store.LockAutoattach(ctx, p.AccountID); err != nil {
			return err //nolint:wrapcheck // the store names the lock
		}
		row, err := s.locked(ctx, p.AccountID, a.Policy.String())
		if err != nil {
			return err
		}
		a, err = s.attachment(ctx, p.AccountID, id)
		if err != nil {
			return err
		}
		if a.Autoattached {
			return &kernel.Invalid{Detail: "Change the policy's autoattach labels to remove an automatic attachment."}
		}
		if !a.Module.IsZero() {
			return s.detachModule(ctx, p, row, a, id, &st)
		}
		st, err = s.deps.Stacks.Get(ctx, p.AccountID, a.Stack)
		if err != nil {
			if errors.Is(err, stacksapi.ErrNotFound) {
				return &Missing{Kind: "policy attachment", ID: id}
			}
			return fmt.Errorf("policies: read detach target: %w", err)
		}
		if err := s.deps.Stacks.Hold(ctx, p.AccountID, st.ID); err != nil {
			if errors.Is(err, stacksapi.ErrNotFound) {
				return &Missing{Kind: "policy attachment", ID: id}
			}
			return fmt.Errorf("policies: hold detach target: %w", err)
		}
		st, err = s.deps.Stacks.Get(ctx, p.AccountID, a.Stack)
		if err != nil {
			if errors.Is(err, stacksapi.ErrNotFound) {
				return &Missing{Kind: "policy attachment", ID: id}
			}
			return fmt.Errorf("policies: read held detach target: %w", err)
		}
		if err := s.action(ctx, p, accessapi.ActionStackPolicyDetach, st.Space); err != nil {
			return err
		}
		if err := s.readable(ctx, p, row.Space, "policy", row.ID.String()); err != nil {
			return err
		}
		if err := s.deps.Store.Detach(ctx, p.AccountID, a.ID); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.attached(ctx, p, row, "STACK", st, policyapi.ChangeDetached)
	})
	return a, st, err //nolint:wrapcheck // each transaction step names its failure
}

// detachModule detaches a, row's attachment id to a module, as Detach
// does a stack's, answering the module in st.
func (s *Service) detachModule(ctx context.Context, p kernel.Principal, row Policy, a Attachment, id string, st *stacksapi.Stack) error {
	var err error
	if *st, err = s.target(ctx, p.AccountID, a); errors.Is(err, stacksapi.ErrNotFound) {
		return &Missing{Kind: "policy attachment", ID: id}
	} else if err != nil {
		return fmt.Errorf("policies: read detach target: %w", err)
	}
	if err := s.action(ctx, p, accessapi.ActionStackPolicyDetach, st.Space); err != nil {
		return err
	}
	if err := s.readable(ctx, p, row.Space, "policy", row.ID.String()); err != nil {
		return err
	}
	if _, ok, err := s.modules.DetachPolicy(ctx, p.AccountID, a.ID); err != nil {
		return fmt.Errorf("policies: detach from module: %w", err)
	} else if !ok {
		return &Missing{Kind: "policy attachment", ID: id}
	}
	return s.attached(ctx, p, row, "MODULE", *st, policyapi.ChangeDetached)
}

// Target is the stack or the module a attaches to.
func (a Attachment) Target() kernel.ULID {
	if a.Module.IsZero() {
		return a.Stack
	}
	return a.Module
}

// Details batches policy-owned attachment projections, excluding unreadable
// targets. Targets are the stacks and the modules the attachments name, by ID.
type Details struct {
	Attachments map[kernel.ULID][]Attachment
	Targets     map[kernel.ULID]stacksapi.Stack
	Evidence    EvidenceProjection
}

func (s *Service) Details(ctx context.Context, p kernel.Principal, rows ...Policy) (Details, error) {
	out := Details{Attachments: map[kernel.ULID][]Attachment{}, Targets: map[kernel.ULID]stacksapi.Stack{}}
	ids := make([]kernel.ULID, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	var err error
	out.Evidence, err = s.ProjectionEvidence(ctx, p, ids, nil, true)
	if err != nil {
		return out, err
	}
	all, err := s.deps.Store.Attachments(ctx, p.AccountID, ids, false)
	if err != nil {
		return out, err //nolint:wrapcheck // the store names the read
	}
	var stackIDs []kernel.ULID
	for _, as := range all {
		for _, a := range as {
			stackIDs = append(stackIDs, a.Stack)
		}
	}
	var onModules []policyapi.ModulePolicyAttachment
	if s.modules != nil {
		onModules, err = s.modules.PolicyAttachments(ctx, p.AccountID, ids...)
		if err != nil {
			return out, fmt.Errorf("policies: read module attachments: %w", err)
		}
	}
	if len(stackIDs)+len(onModules) == 0 {
		return out, nil
	}
	read, err := s.deps.Authz.Reachable(ctx, p, accessapi.ActionSpaceRead)
	if err != nil {
		return out, fmt.Errorf("policies: readable attachment targets: %w", err)
	}
	out.Targets, err = s.deps.Stacks.ByIDs(ctx, p.AccountID, stackIDs)
	if err != nil {
		return out, fmt.Errorf("policies: read attachment targets: %w", err)
	}
	tree, targetLabels, err := s.selectionData(ctx, p.AccountID, stackIDs)
	if err != nil {
		return out, err
	}
	policies := make(map[kernel.ULID]Policy, len(rows))
	for _, row := range rows {
		policies[row.ID] = row
	}
	for id, as := range all {
		for _, a := range as {
			st, ok := out.Targets[a.Stack]
			if ok && slices.Contains(read, st.Space) && effective(tree, policies[id], a, st, targetLabels[st.ID]) {
				out.Attachments[id] = append(out.Attachments[id], a)
			}
		}
	}
	if len(onModules) == 0 {
		return out, nil
	}
	modules, err := s.modules.Labelled(ctx, p.AccountID, read)
	if err != nil {
		return out, fmt.Errorf("policies: read attached modules: %w", err)
	}
	byModule := make(map[kernel.ULID]policyapi.Module, len(modules))
	for _, m := range modules {
		byModule[m.ID] = m
	}
	for _, a := range onModules {
		if m, ok := byModule[a.Module]; ok && moduleEffective(tree, policies[a.Policy], a, m) {
			out.Targets[m.ID] = moduleStack(p.AccountID, m)
			out.Attachments[a.Policy] = append(out.Attachments[a.Policy], moduleAttachment(a))
		}
	}
	return out, nil
}

// moduleEffective reports whether a, p's attachment to m, is in effect: p's
// type attaches to a module, m reaches p's space, and an automatic a still
// matches m's labels.
func moduleEffective(tree []accessapi.SpaceNode, p Policy, a policyapi.ModulePolicyAttachment, m policyapi.Module) bool {
	return moduleAttachable(p.Type) && reachable(tree, m.Space, p.Space) && (!a.Auto || automaticMatch(p.Labels, m.Labels))
}

// StackAttachment reads an attachment only under its actual target stack.
func (s *Service) StackAttachment(ctx context.Context, p kernel.Principal, stack, id string) (Attachment, Policy, error) {
	st, err := s.stack(ctx, p.AccountID, stack, false)
	if err != nil {
		return Attachment{}, Policy{}, err
	}
	if err := s.readable(ctx, p, st.Space, "stack", stack); err != nil {
		return Attachment{}, Policy{}, err
	}
	a, err := s.attachment(ctx, p.AccountID, id)
	if err != nil {
		return a, Policy{}, err
	}
	if a.Stack != st.ID {
		return a, Policy{}, &Missing{Kind: "policy attachment", ID: id}
	}
	row, err := s.Get(ctx, p.AccountID, a.Policy.String())
	if err != nil {
		return a, row, err
	}
	if err := s.readable(ctx, p, row.Space, "policy attachment", id); err != nil {
		return a, row, err
	}
	if err := s.checkEffective(ctx, row, a, st); err != nil {
		return a, row, err
	}
	return a, row, nil
}

// AttachedPolicies implements the stack-owned back edge without importing stacks
// internals or exposing another account's or unreadable policy's source.
func (s *Service) AttachedPolicies(ctx context.Context, p kernel.Principal, stacks []kernel.ULID) (map[kernel.ULID][]stacksapi.AttachedPolicy, error) {
	out := map[kernel.ULID][]stacksapi.AttachedPolicy{}
	all, err := s.deps.Store.Attachments(ctx, p.AccountID, stacks, true)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	var ids []kernel.ULID
	for _, as := range all {
		for _, a := range as {
			ids = append(ids, a.Policy)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.deps.Store.ByIDs(ctx, p.AccountID, ids)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	read, err := s.deps.Authz.Reachable(ctx, p, accessapi.ActionSpaceRead)
	if err != nil {
		return nil, fmt.Errorf("policies: readable stack projections: %w", err)
	}
	targets, err := s.deps.Stacks.ByIDs(ctx, p.AccountID, stacks)
	if err != nil {
		return nil, fmt.Errorf("policies: read projection targets: %w", err)
	}
	tree, targetLabels, err := s.selectionData(ctx, p.AccountID, stacks)
	if err != nil {
		return nil, err
	}
	for stack, as := range all {
		for _, a := range as {
			row, ok := rows[a.Policy]
			st, hasTarget := targets[stack]
			if ok && hasTarget && slices.Contains(read, row.Space) && slices.Contains(read, st.Space) && effective(tree, row, a, st, targetLabels[stack]) {
				out[stack] = append(
					out[stack],
					stacksapi.AttachedPolicy{
						ID:           a.ID,
						Policy:       row.ID,
						Name:         row.Name,
						Body:         row.Body,
						Type:         string(row.Type),
						Labels:       row.Labels,
						Autoattached: a.Autoattached,
						TemplateSlug: row.TemplateSlug(),
					},
				)
			}
		}
		if len(out[stack]) > 0 {
			policyIDs := make([]kernel.ULID, len(out[stack]))
			for i, policy := range out[stack] {
				policyIDs[i] = policy.Policy
			}
			projection, err := s.ProjectionEvidence(ctx, p, policyIDs, &stack, false)
			if err != nil {
				return nil, err
			}
			for i := range out[stack] {
				for _, record := range projection.Records[out[stack][i].Policy] {
					out[stack][i].EvaluationRecords = append(
						out[stack][i].EvaluationRecords,
						stacksapi.PolicyEvaluationRecord{ID: record.ID, Outcome: record.Outcome, CreatedAt: record.At},
					)
				}
			}
		}
		slices.SortFunc(out[stack], func(a, b stacksapi.AttachedPolicy) int {
			if a.Name < b.Name {
				return -1
			}
			if a.Name > b.Name {
				return 1
			}
			return bytes.Compare(a.Policy[:], b.Policy[:])
		})
	}
	return out, nil
}

func effective(tree []accessapi.SpaceNode, p Policy, a Attachment, st stacksapi.Stack, labels []string) bool {
	return attachable(p.Type) && reachable(tree, st.Space, p.Space) && (!a.Autoattached || automaticMatch(p.Labels, labels))
}

// Selection reads current reach and labels as well as persisted relations: a
// delayed cleanup job must never expose a relation outside its current scope.
func (s *Service) selectionData(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) ([]accessapi.SpaceNode, map[kernel.ULID][]string, error) {
	tree, err := s.deps.Spaces.Tree(ctx, acct)
	if err != nil {
		return nil, nil, fmt.Errorf("policies: read effective reach: %w", err)
	}
	labels, err := s.deps.Stacks.Labels(ctx, acct, stacks)
	if err != nil {
		return nil, nil, fmt.Errorf("policies: read effective labels: %w", err)
	}
	return tree, labels, nil
}

func (s *Service) checkEffective(ctx context.Context, p Policy, a Attachment, st stacksapi.Stack) error {
	if !a.Module.IsZero() {
		return s.checkModuleEffective(ctx, p, a, st)
	}
	tree, labels, err := s.selectionData(ctx, p.Account, []kernel.ULID{st.ID})
	if err != nil {
		return err
	}
	if !effective(tree, p, a, st, labels[st.ID]) {
		return &Missing{Kind: "policy attachment", ID: a.ID.String()}
	}
	return nil
}
