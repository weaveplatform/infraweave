package dependency

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// ReferenceInput is a reference as a write gives it. Type is
// stacksapi.ReferenceEnvironmentVariable when it is nil, and an empty
// Expression is none.
type ReferenceInput struct {
	OutputName    string
	InputName     string
	Type          *string
	TriggerAlways bool
	Expression    *string
}

// ReferenceUpdate replaces the reference ID's fields with its input's.
type ReferenceUpdate struct {
	ID string
	ReferenceInput
}

// AddReferences adds ins to p's account's dependency id, all or none, and
// answers them in order. Each is checked, its expression type-checked on
// the output-reference surface, with each refusal at the pointer at gives
// its index; an input name the dependency already maps is an *Exists. A
// reference may name an output the upstream does not have yet.
//
// ref: report 18 § "4.5 Output references"
func (s *Service) AddReferences(ctx context.Context, p kernel.Principal, id string, ins []ReferenceInput, at func(int) string) ([]stacksapi.Reference, error) {
	out, err := s.checkReferences(ins, at)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].ID = kernel.NewULID()
	}
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		d, err := newReads(s, p).editable(ctx, id, true, accessapi.ActionStackDependenciesReferencesManage)
		if err != nil {
			return err
		}
		if err := s.store.AddReferences(ctx, p.AccountID, d.ID, out); err != nil {
			return referenceError(err, d)
		}
		d.Version++
		if err := s.store.Write(ctx, d); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.audit(ctx, p, audit.StackDependencyUpdate, "UPDATE", d, referenceBody(out))
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // each step in the transaction names itself
	}
	return out, nil
}

// UpdateReferences replaces the fields of each of p's account's
// references ups names, all or none, and answers them in order. Each
// needs STACK_DEPENDENCIES_REFERENCES_MANAGE on its dependant's space; a reference p may not read is
// a *NoReference, as one the account lacks is.
func (s *Service) UpdateReferences(ctx context.Context, p kernel.Principal, ups []ReferenceUpdate, at func(int) string) ([]stacksapi.Reference, error) {
	ins := make([]ReferenceInput, len(ups))
	ids := make([]string, len(ups))
	for i, u := range ups {
		ins[i], ids[i] = u.ReferenceInput, u.ID
	}
	out, err := s.checkReferences(ins, at)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for i, id := range ids {
		if seen[id] {
			return nil, &kernel.Invalid{
				Detail: fmt.Sprintf("Reference %s is named more than once.", id),
				Errors: []kernel.FieldError{{
					Pointer: at(i) + "/id", Reason: kernel.ReasonDuplicate,
					Message: fmt.Sprintf("Reference %s is named more than once.", id),
				}},
			}
		}
		seen[id] = true
	}
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		owned, deps, err := s.lockReferences(ctx, p, ids)
		if err != nil {
			return err
		}
		for i := range out {
			out[i].ID = owned[i].ID
			r := Owned{Reference: out[i], Dependency: owned[i].Dependency}
			if err := s.store.WriteReference(ctx, p.AccountID, r); err != nil {
				return referenceError(err, deps[r.Dependency])
			}
		}
		return s.changedReferences(ctx, p, owned, deps, out)
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // each step in the transaction names itself
	}
	return out, nil
}

// DeleteReferences deletes p's account's references ids, all or none, and
// answers them as they were, as UpdateReferences finds them; a repeated
// ID deletes its reference once.
func (s *Service) DeleteReferences(ctx context.Context, p kernel.Principal, ids []string) ([]stacksapi.Reference, error) {
	var once []string
	seen := map[string]bool{}
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			once = append(once, id)
		}
	}
	var out []stacksapi.Reference
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		owned, deps, err := s.lockReferences(ctx, p, once)
		if err != nil {
			return err
		}
		refs := make([]kernel.ULID, len(owned))
		out = make([]stacksapi.Reference, len(owned))
		for i, r := range owned {
			refs[i], out[i] = r.ID, r.Reference
		}
		if err := s.store.DeleteReferences(ctx, p.AccountID, refs); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		return s.changedReferences(ctx, p, owned, deps, out)
	})
	if err != nil {
		return nil, err //nolint:wrapcheck // each step in the transaction names itself
	}
	return out, nil
}

// lockReferences reads the references ids in order, each with its
// dependency locked and editable by p. Every write of a reference locks
// its dependency first, so the references read again after the locks are
// as they stay until the transaction ends, and the dependencies are
// locked in ID order, so two writers never wait on each other.
func (s *Service) lockReferences(ctx context.Context, p kernel.Principal, ids []string) ([]Owned, map[kernel.ULID]Dependency, error) {
	refs := make([]kernel.ULID, len(ids))
	for i, id := range ids {
		ref, err := kernel.ParseULID(id)
		if err != nil {
			return nil, nil, &NoReference{ID: id}
		}
		refs[i] = ref
	}
	found, err := s.store.References(ctx, p.AccountID, refs)
	if err != nil {
		return nil, nil, err //nolint:wrapcheck // the store names the read
	}
	var depIDs []kernel.ULID
	for _, r := range found {
		depIDs = append(depIDs, r.Dependency)
	}
	checks := newReads(s, p)
	deps := map[kernel.ULID]Dependency{}
	for _, dep := range sortedIDs(depIDs) {
		d, err := checks.editable(ctx, dep.String(), true, accessapi.ActionStackDependenciesReferencesManage)
		if err != nil {
			return nil, nil, err
		}
		deps[dep] = d
	}
	if found, err = s.store.References(ctx, p.AccountID, refs); err != nil {
		return nil, nil, err //nolint:wrapcheck // as above
	}
	byID := make(map[kernel.ULID]Owned, len(found))
	for _, r := range found {
		byID[r.ID] = r
	}
	out := make([]Owned, len(refs))
	for i, ref := range refs {
		r, ok := byID[ref]
		if _, locked := deps[r.Dependency]; !ok || !locked {
			return nil, nil, &NoReference{ID: ids[i]}
		}
		out[i] = r
	}
	return out, deps, nil
}

// changedReferences moves on the version of each dependency of owned and
// audits the change, with the references after it, refs, in owned's
// order.
func (s *Service) changedReferences(ctx context.Context, p kernel.Principal, owned []Owned, deps map[kernel.ULID]Dependency, refs []stacksapi.Reference) error {
	byDep := map[kernel.ULID][]stacksapi.Reference{}
	for i, r := range owned {
		byDep[r.Dependency] = append(byDep[r.Dependency], refs[i])
	}
	for _, id := range sortedIDs(mapKeys(byDep)) {
		d := deps[id]
		d.Version++
		if err := s.store.Write(ctx, d); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if err := s.audit(ctx, p, audit.StackDependencyUpdate, "UPDATE", d, referenceBody(byDep[id])); err != nil {
			return err
		}
	}
	return nil
}

func mapKeys[V any](m map[kernel.ULID]V) []kernel.ULID {
	out := make([]kernel.ULID, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// referenceBody is the audit entry's body of a change to refs: their IDs
// and the names they map.
func referenceBody(refs []stacksapi.Reference) any {
	type entry struct {
		ID         string `json:"id"`
		OutputName string `json:"outputName"`
		InputName  string `json:"inputName"`
	}
	out := make([]entry, len(refs))
	for i, r := range refs {
		out[i] = entry{ID: r.ID.String(), OutputName: r.OutputName, InputName: r.InputName}
	}
	return map[string]any{"references": out}
}

// referenceError is err of writing a reference of d, naming the input.
func referenceError(err error, d Dependency) error {
	if e, ok := errors.AsType[*Exists](err); ok {
		e.Detail = fmt.Sprintf("The dependency of %s on %s already maps the input %s.",
			d.Stack.Slug, d.DependsOn.Slug, e.Detail)
		return e
	}
	return err
}

// checkReferences checks ins, each at the pointer at gives its index, and
// returns them as references without IDs: every refusal in one
// *kernel.Invalid. Two inputs of one write mapping the same input name
// are refused at the second.
func (s *Service) checkReferences(ins []ReferenceInput, at func(int) string) ([]stacksapi.Reference, error) {
	inv := &kernel.Invalid{Detail: "The references are invalid."}
	out := make([]stacksapi.Reference, len(ins))
	names := map[string]bool{}
	for i, in := range ins {
		ptr := at(i)
		r := stacksapi.Reference{
			OutputName: in.OutputName, InputName: in.InputName,
			Type: stacksapi.ReferenceEnvironmentVariable, TriggerAlways: in.TriggerAlways,
		}
		if in.Type != nil {
			r.Type = *in.Type
		}
		for _, f := range []struct{ name, value string }{
			{"outputName", in.OutputName}, {"inputName", in.InputName},
		} {
			if strings.TrimSpace(f.value) == "" {
				inv.Errors = append(inv.Errors, kernel.FieldError{
					Pointer: ptr + "/" + f.name, Reason: kernel.ReasonRequired,
					Message: f.name + " may not be empty.",
				})
			}
		}
		if r.Type != stacksapi.ReferenceEnvironmentVariable && r.Type != stacksapi.ReferenceFileMount {
			inv.Errors = append(inv.Errors, kernel.FieldError{
				Pointer: ptr + "/type", Reason: kernel.ReasonEnum,
				Message: fmt.Sprintf("type is %s or %s.",
					stacksapi.ReferenceEnvironmentVariable, stacksapi.ReferenceFileMount),
			})
		}
		if names[in.InputName] {
			inv.Errors = append(inv.Errors, kernel.FieldError{
				Pointer: ptr + "/inputName", Reason: kernel.ReasonDuplicate,
				Message: fmt.Sprintf("Another reference maps the input %s.", in.InputName),
			})
		}
		names[in.InputName] = true
		if in.Expression != nil && *in.Expression != "" {
			errs, err := s.checkExpression(*in.Expression, ptr+"/expression")
			if err != nil {
				return nil, err
			}
			inv.Errors = append(inv.Errors, errs...)
			r.Expression = in.Expression
		}
		out[i] = r
	}
	if len(inv.Errors) > 0 {
		return nil, inv
	}
	return out, nil
}

// checkExpression type-checks source on the output-reference surface, an
// error item at pointer for each error it finds.
//
// ref: decision 0024 § "Diagnostics"
func (s *Service) checkExpression(source, pointer string) ([]kernel.FieldError, error) {
	s.mu.RLock()
	c := s.exprs
	s.mu.RUnlock()
	if c == nil {
		return nil, errNoChecker
	}
	chk, err := c.Check(expr.Request{Surface: Surface, Form: expr.FormExpression, Source: source})
	if err != nil {
		return nil, fmt.Errorf("stacks: check an output reference: %w", err)
	}
	var out []kernel.FieldError
	for _, d := range chk.Diagnostics {
		if d.Severity == expr.SeverityError {
			out = append(out, d.FieldError(pointer))
		}
	}
	return out, nil
}

// Surface is the output-reference expression surface's name.
const Surface = stacksapi.ReferenceSurface

// The output-reference surface's variables: value, the referenced output
// as the tool wrote it, of any JSON type, and outputs, every output of the
// upstream stack by name.
const (
	valueVariable   = stacksapi.ReferenceValue
	outputsVariable = stacksapi.ReferenceOutputs
)

var outputsSchema = json.RawMessage(`{"type": "object", "additionalProperties": true}`)

// Surface is the output-reference surface, with value and outputs; a
// context is a dependency, by ID, which whoever may read both its stacks
// reads.
//
// ref: decision 0024 § "Surfaces and their variables"
func (s *Service) Surface() expr.Surface {
	return expr.Surface{
		Name: Surface,
		Variables: []expr.Variable{
			{Name: valueVariable},
			{Name: outputsVariable, Schema: outputsSchema},
		},
		Env: s.surfaceContext,
	}
}

// surfaceContext describes the dependency ref for p, with an empty
// sample: the upstream's outputs are known only when a run hands them
// over. A dependency p cannot read is expr.ErrNoContext, as a missing one
// is.
func (s *Service) surfaceContext(ctx context.Context, p kernel.Principal, ref string) (expr.Context, error) {
	id, err := kernel.ParseULID(ref)
	if err != nil {
		return expr.Context{}, fmt.Errorf("%w: %q", expr.ErrNoContext, ref)
	}
	d, err := s.store.Get(ctx, p.AccountID, id, false)
	if errors.Is(err, ErrNoDependency) {
		return expr.Context{}, fmt.Errorf("%w: %w", expr.ErrNoContext, err)
	}
	if err != nil {
		return expr.Context{}, err //nolint:wrapcheck // the store names the read
	}
	if ok, err := newReads(s, p).both(ctx, d.Dependency); err != nil {
		return expr.Context{}, err
	} else if !ok {
		return expr.Context{}, fmt.Errorf("%w: %w", expr.ErrNoContext, ErrNoDependency)
	}
	return expr.Context{Sample: map[string]any{valueVariable: "", outputsVariable: map[string]any{}}}, nil
}
