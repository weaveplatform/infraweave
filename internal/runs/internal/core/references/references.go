package references

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Output is one of a stack's outputs as the last successful tracked run
// with an apply phase kept it: Value is its JSON, nil for a sensitive
// output whose stack or worker pool did not allow its value to be kept,
// and Run the run that wrote it.
type Output struct {
	Name      string
	Value     json.RawMessage
	Sensitive bool
	Run       kernel.ULID
}

// Store reads the outputs references resolve against. It joins the
// transaction its context carries.
type Store interface {
	// ReferencedOutputs reads the outputs of each of acct's stacks, by
	// stack and then by name, opening every kept value, sensitive or not;
	// a stack with none is absent.
	ReferencedOutputs(ctx context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]map[string]Output, error)
}

// Evaluator checks and evaluates expressions; the expression registry is
// one.
type Evaluator interface {
	Check(req expr.Request) (expr.Check, error)
	Evaluate(ctx context.Context, req expr.Request, in expr.Input) (expr.Result, error)
}

// Value is what a dependant's run receives for one reference: Text, the
// environment variable's value, under the reference's input name, and
// Sensitive when it carries a sensitive output, so it travels only sealed.
type Value struct {
	Dependency kernel.ULID
	Upstream   stacksapi.Stack
	Reference  stacksapi.Reference
	Text       string
	Sensitive  bool
}

// Digest is v's text as its dependant's runs compare it, empty for a
// sensitive value, which is never compared outside the sealed handover.
func (v Value) Digest() string {
	if v.Sensitive {
		return ""
	}
	sum := sha256.Sum256([]byte(v.Text))
	return hex.EncodeToString(sum[:])
}

// Missing is a reference whose output its upstream does not hold, or
// holds with no value.
type Missing struct {
	Upstream  stacksapi.Stack
	Reference stacksapi.Reference
}

// String is m as the run's failure names it: the upstream's slug and its
// output, then the input it maps to.
//
// ref: report 18 § "4.5 Output references"
func (m Missing) String() string {
	return m.Upstream.Slug + "." + m.Reference.OutputName + " => " + m.Reference.InputName
}

// MissingError is the failure of a run that cannot start without its
// missing inputs.
//
// ref: report 18 § "4.5 Output references"
func MissingError(ms []Missing) *kernel.Invalid {
	names := make([]string, len(ms))
	for i, m := range ms {
		names[i] = m.String()
	}
	return &kernel.Invalid{Detail: "the following inputs are missing: " + strings.Join(names, ", ")}
}

// Resolution is what a stack's references resolve to: a Value for each
// whose output is held, and the Missing rest, in the order of the
// dependencies and their references.
type Resolution struct {
	Values  []Value
	Missing []Missing
}

// Resolver resolves references against their upstreams' outputs.
type Resolver struct {
	store    Store
	versions runsapi.StateOutputs
	exprs    Evaluator
}

// New returns the resolver over store.
func New(store Store) *Resolver { return &Resolver{store: store} }

// SetVersions binds the state domain's versions, which internal/app
// constructs after the runs domain. Until they are bound, an expression's
// outputs are the upstream's kept outputs.
func (r *Resolver) SetVersions(v runsapi.StateOutputs) { r.versions = v }

// Versions is the state domain's versions SetVersions bound, nil before.
func (r *Resolver) Versions() runsapi.StateOutputs { return r.versions }

// BindExpressions binds the expression registry, which internal/app builds
// after it constructs the domains that declare surfaces. Until it is
// bound, a reference with an expression does not resolve.
func (r *Resolver) BindExpressions(e Evaluator) { r.exprs = e }

// ErrNoEvaluator is a reference with an expression to resolve before
// BindExpressions.
var ErrNoEvaluator = errors.New("runs: no expression registry is bound")

// Resolve resolves the references of deps, the dependencies of one stack
// in acct, each to its upstream's output, or the result of its expression
// over that output, as value, and the upstream's outputs, as outputs. A
// reference whose output the upstream does not hold with a value is
// missing. An expression that fails is a *kernel.Invalid naming the
// reference, whose message is left out when the reference reads a
// sensitive output.
//
// ref: report 18 § "4.5 Output references"
// ref: decision 0024 § "Surfaces and their variables"
func (r *Resolver) Resolve(ctx context.Context, acct kernel.AccountID, deps []stacksapi.Dependency) (Resolution, error) {
	var ups []kernel.ULID
	for _, d := range deps {
		if len(d.References) > 0 && !slices.Contains(ups, d.DependsOn.ID) {
			ups = append(ups, d.DependsOn.ID)
		}
	}
	var out Resolution
	if len(ups) == 0 {
		return out, nil
	}
	held, err := r.store.ReferencedOutputs(ctx, acct, ups)
	if err != nil {
		return Resolution{}, err //nolint:wrapcheck // the store names the read
	}
	for _, d := range deps {
		outs := held[d.DependsOn.ID]
		var state *[]runsapi.StateOutput
		for _, ref := range d.References {
			o, ok := outs[ref.OutputName]
			if !ok || o.Value == nil {
				out.Missing = append(out.Missing, Missing{Upstream: d.DependsOn, Reference: ref})
				continue
			}
			v := Value{Dependency: d.ID, Upstream: d.DependsOn, Reference: ref, Sensitive: o.Sensitive}
			if ref.Expression == nil {
				if v.Text, err = text(o.Value); err != nil {
					return Resolution{}, fmt.Errorf("runs: stack %s's output %s: %w", d.DependsOn.Slug, o.Name, err)
				}
				out.Values = append(out.Values, v)
				continue
			}
			if state == nil {
				read, err := r.stateOutputs(ctx, acct, d.DependsOn.ID)
				if err != nil {
					return Resolution{}, err
				}
				state = &read
			}
			if err := r.evaluate(ctx, &v, o, outs, *state); err != nil {
				return Resolution{}, err
			}
			out.Values = append(out.Values, v)
		}
	}
	return out, nil
}

// stateOutputs reads the outputs of the current state version of acct's
// stack, none before SetVersions or for a stack whose state infraweave
// does not keep.
func (r *Resolver) stateOutputs(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) ([]runsapi.StateOutput, error) {
	if r.versions == nil {
		return nil, nil
	}
	out, err := r.versions.Outputs(ctx, acct, stack)
	if err != nil {
		return nil, fmt.Errorf("runs: read the state outputs of stack %s: %w", stack, err)
	}
	return out, nil
}

// evaluate sets v's text to its reference's expression over o, as value,
// and the upstream's outputs, as outputs: those of its current state
// version, else those it keeps. A sensitive output is among outputs only
// where the expression reads it by a literal key and the upstream keeps
// its value, as its stack and worker pool allow, so no other reading
// reaches it; reading one makes v sensitive.
//
// ref: decision 0024 § "Surfaces and their variables"
// ref: decision 0024 § "Determinism"
func (r *Resolver) evaluate(ctx context.Context, v *Value, o Output, kept map[string]Output, state []runsapi.StateOutput) error {
	if r.exprs == nil {
		return ErrNoEvaluator
	}
	req := expr.Request{Surface: stacksapi.ReferenceSurface, Form: expr.FormExpression, Source: *v.Reference.Expression}
	chk, err := r.exprs.Check(req)
	if err != nil {
		return fmt.Errorf("runs: check reference %s's expression: %w", v.Reference.InputName, err)
	}
	literal := map[string]bool{}
	for _, rd := range chk.Reads {
		if rd.Variable == stacksapi.ReferenceOutputs {
			literal[rd.Key] = true
		}
	}
	outputs := map[string]any{}
	add := func(name string, raw json.RawMessage, sensitive bool) {
		if sensitive {
			if k, ok := kept[name]; !literal[name] || !ok || k.Value == nil {
				return
			}
			v.Sensitive = true
		}
		var decoded any
		if json.Unmarshal(raw, &decoded) == nil {
			outputs[name] = decoded
		}
	}
	if len(state) > 0 {
		for _, s := range state {
			add(s.Name, s.Value, s.Sensitive)
		}
	} else {
		for _, k := range kept {
			if k.Value != nil {
				add(k.Name, k.Value, k.Sensitive)
			}
		}
	}
	var value any
	_ = json.Unmarshal(o.Value, &value) // the store keeps only the tool's JSON
	in := expr.Input{
		Now:    o.Run.Time(),
		Seed:   binary.BigEndian.Uint64(o.Run[len(o.Run)-8:]),
		Values: map[string]any{stacksapi.ReferenceValue: value, stacksapi.ReferenceOutputs: outputs},
	}
	res, err := r.exprs.Evaluate(ctx, req, in)
	if err == nil {
		var s string
		if s, err = text(res.Value); err == nil {
			v.Text = s
			return nil
		}
	}
	_, failed := errors.AsType[*expr.Failed](err)
	_, broken := errors.AsType[*expr.CheckError](err)
	if !failed && !broken && !errors.Is(err, errText) {
		return fmt.Errorf("runs: evaluate reference %s's expression: %w", v.Reference.InputName, err)
	}
	detail := fmt.Sprintf("The expression of the reference to %s.%s does not evaluate",
		v.Upstream.Slug, v.Reference.OutputName)
	if v.Sensitive {
		return &kernel.Invalid{Detail: detail + "."}
	}
	return &kernel.Invalid{Detail: detail + ": " + err.Error()}
}

// errText is a value that has no text, such as NaN.
var errText = errors.New("its value has no text")

// text is a value as an environment variable holds it: a string as it
// is, any other value as JSON. raw is JSON the tool wrote, or a value an
// expression gave.
func text(v any) (string, error) {
	if raw, ok := v.(json.RawMessage); ok {
		var s string
		if json.Unmarshal(raw, &s) == nil {
			return s, nil
		}
		var c bytes.Buffer
		if json.Compact(&c, raw) != nil {
			return "", errText
		}
		return c.String(), nil
	}
	if s, ok := v.(string); ok {
		return s, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", errText
	}
	return string(b), nil
}
