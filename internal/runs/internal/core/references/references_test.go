package references_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/references"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	stateapi "github.com/weaveplatform/infraweave/internal/state/api"
)

var errBroken = errors.New("broken")

// Registry is an expression registry with the output-reference surface
// as the stacks domain declares it.
func Registry(t *testing.T) *expr.Registry {
	t.Helper()
	r, err := expr.NewRegistry(expr.Defaults(), expr.Surface{
		Name: stacksapi.ReferenceSurface,
		Variables: []expr.Variable{
			{Name: stacksapi.ReferenceValue},
			{Name: stacksapi.ReferenceOutputs, Schema: json.RawMessage(`{"type": "object", "additionalProperties": true}`)},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// store holds each stack's kept outputs.
type store struct {
	outputs map[kernel.ULID]map[string]references.Output
	fail    bool
}

func (s *store) ReferencedOutputs(_ context.Context, _ kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]map[string]references.Output, error) {
	if s.fail {
		return nil, errBroken
	}
	out := map[kernel.ULID]map[string]references.Output{}
	for _, id := range stacks {
		if o, ok := s.outputs[id]; ok {
			out[id] = o
		}
	}
	return out, nil
}

// versions holds each stack's state outputs.
type versions struct {
	stateapi.Versions
	outputs map[kernel.ULID][]stateapi.Output
	fail    bool
}

func (v *versions) Outputs(_ context.Context, _ kernel.AccountID, stack kernel.ULID) ([]stateapi.Output, error) {
	if v.fail {
		return nil, errBroken
	}
	return v.outputs[stack], nil
}

// world is an upstream stack, net, its kept and state outputs, and a
// resolver over them.
type world struct {
	acct     kernel.AccountID
	net      stacksapi.Stack
	store    *store
	versions *versions
	resolver *references.Resolver
}

func newWorld(t *testing.T) *world {
	t.Helper()
	net := stacksapi.Stack{ID: kernel.NewULID(), Slug: "net"}
	run := kernel.NewULID()
	w := &world{
		acct: kernel.NewAccountID(), net: net,
		store: &store{outputs: map[kernel.ULID]map[string]references.Output{net.ID: {
			"vpc":    {Name: "vpc", Value: json.RawMessage(`"vpc-1"`), Run: run},
			"count":  {Name: "count", Value: json.RawMessage(`3`), Run: run},
			"tags":   {Name: "tags", Value: json.RawMessage(`{ "b": 1, "a": [true] }`), Run: run},
			"key":    {Name: "key", Value: json.RawMessage(`"s3cret"`), Sensitive: true, Run: run},
			"hidden": {Name: "hidden", Sensitive: true, Run: run},
		}}},
		versions: &versions{outputs: map[kernel.ULID][]stateapi.Output{net.ID: {
			{Name: "vpc", Value: json.RawMessage(`"vpc-state"`)},
			{Name: "key", Value: json.RawMessage(`"s3cret"`), Sensitive: true},
			{Name: "hidden", Value: json.RawMessage(`"h1dden"`), Sensitive: true},
		}}},
	}
	w.resolver = references.New(w.store)
	w.resolver.BindExpressions(Registry(t))
	w.resolver.SetVersions(w.versions)
	return w
}

// dependency is a dependency on net with refs.
func (w *world) dependency(refs ...stacksapi.Reference) stacksapi.Dependency {
	return stacksapi.Dependency{ID: kernel.NewULID(), DependsOn: w.net, References: refs}
}

func ref(output, input string, expression ...string) stacksapi.Reference {
	r := stacksapi.Reference{ID: kernel.NewULID(), OutputName: output, InputName: input}
	if len(expression) > 0 {
		r.Expression = &expression[0]
	}
	return r
}

// TestUnitResolveHandsEachOutputAsItsTextOrItsExpressionsResult resolves
// a string output as it is and any other as compact JSON, an expression
// over value and the state's outputs, and a sensitive output, or an
// expression that reads one by its literal key, as sensitive; an output
// the upstream lacks, or keeps with no value, is missing.
func TestUnitResolveHandsEachOutputAsItsTextOrItsExpressionsResult(t *testing.T) {
	w := newWorld(t)
	res, err := w.resolver.Resolve(t.Context(), w.acct, []stacksapi.Dependency{
		{ID: kernel.NewULID(), DependsOn: stacksapi.Stack{ID: kernel.NewULID()}},
		w.dependency(
			ref("vpc", "TF_VAR_vpc"),
			ref("count", "COUNT"),
			ref("tags", "TAGS"),
			ref("key", "KEY"),
			ref("vpc", "UPPER", `value.upperAscii() + "/" + outputs.vpc`),
			ref("count", "DOUBLE", `value * 2.0`),
			ref("vpc", "READS_KEY", `outputs.key.size()`),
			ref("vpc", "DYNAMIC", `outputs.exists(k, k == "key") || outputs.exists(k, k == "hidden")`),
			ref("absent", "ABSENT"),
			ref("hidden", "HIDDEN"),
		),
	})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	sensitive := map[string]bool{}
	for _, v := range res.Values {
		got[v.Reference.InputName], sensitive[v.Reference.InputName] = v.Text, v.Sensitive
		if v.Upstream.Slug != "net" {
			t.Errorf("%s's upstream is %q", v.Reference.InputName, v.Upstream.Slug)
		}
	}
	for name, want := range map[string]string{
		"TF_VAR_vpc": "vpc-1", "COUNT": "3", "TAGS": `{"b":1,"a":[true]}`, "KEY": "s3cret",
		"UPPER": "VPC-1/vpc-state", "DOUBLE": "6", "READS_KEY": "6", "DYNAMIC": "false",
	} {
		if got[name] != want {
			t.Errorf("%s = %q, want %q", name, got[name], want)
		}
	}
	for name, want := range map[string]bool{"TF_VAR_vpc": false, "KEY": true, "UPPER": false, "READS_KEY": true, "DYNAMIC": false} {
		if sensitive[name] != want {
			t.Errorf("%s sensitive = %t, want %t", name, sensitive[name], want)
		}
	}
	if len(res.Missing) != 2 || res.Missing[0].String() != "net.absent => ABSENT" ||
		res.Missing[1].String() != "net.hidden => HIDDEN" {
		t.Errorf("missing = %v", res.Missing)
	}
	if e := references.MissingError(res.Missing); e.Detail != "the following inputs are missing: net.absent => ABSENT, net.hidden => HIDDEN" {
		t.Errorf("failure = %q", e.Detail)
	}
	for _, v := range res.Values {
		if d := v.Digest(); (d == "") != v.Sensitive {
			t.Errorf("%s's digest = %q, sensitive %t", v.Reference.InputName, d, v.Sensitive)
		}
	}
}

// TestUnitResolveReadsTheKeptOutputsWithoutState gives an expression the
// outputs the upstream keeps when it has no state outputs, as before
// SetVersions or for a stack whose state infraweave does not keep, and
// reads no state for a dependency whose references have no expression.
func TestUnitResolveReadsTheKeptOutputsWithoutState(t *testing.T) {
	w := newWorld(t)
	w.versions.outputs = nil
	res, err := w.resolver.Resolve(t.Context(), w.acct, []stacksapi.Dependency{
		w.dependency(ref("vpc", "V", `outputs.vpc + string(int(outputs.count)) + string(outputs.?hidden.orValue("-"))`)),
	})
	if err != nil || len(res.Values) != 1 || res.Values[0].Text != "vpc-13-" {
		t.Errorf("Resolve = %+v, %v", res, err)
	}
	unbound := references.New(w.store)
	unbound.BindExpressions(Registry(t))
	if unbound.Versions() != nil {
		t.Error("an unbound resolver has versions")
	}
	res, err = unbound.Resolve(t.Context(), w.acct, []stacksapi.Dependency{w.dependency(ref("vpc", "V", `outputs.vpc`))})
	if err != nil || res.Values[0].Text != "vpc-1" {
		t.Errorf("Resolve before SetVersions = %+v, %v", res, err)
	}
	w.versions.fail = true
	if _, err := w.resolver.Resolve(t.Context(), w.acct, []stacksapi.Dependency{w.dependency(ref("vpc", "V"))}); err != nil {
		t.Errorf("a reference without an expression read the state: %v", err)
	}
}

// TestUnitResolveNamesAnExpressionThatDoesNotEvaluate refuses an
// expression that fails, or whose result has no text, as a
// *kernel.Invalid naming the reference, with the failure's message only
// when no sensitive output is read; and answers each port's failure.
func TestUnitResolveNamesAnExpressionThatDoesNotEvaluate(t *testing.T) {
	w := newWorld(t)
	for _, tc := range []struct {
		ref    stacksapi.Reference
		detail string
	}{
		{ref("vpc", "F", `fail("no " + value)`), "The expression of the reference to net.vpc does not evaluate: no vpc-1"},
		{ref("key", "F", `fail("no " + value)`), "The expression of the reference to net.key does not evaluate."},
		{ref("count", "F", `0.0 / 0.0`), "The expression of the reference to net.count does not evaluate: its value has no text"},
		{ref("vpc", "F", `value +`), "The expression of the reference to net.vpc does not evaluate: "},
	} {
		_, err := w.resolver.Resolve(t.Context(), w.acct, []stacksapi.Dependency{w.dependency(tc.ref)})
		inv, ok := errors.AsType[*kernel.Invalid](err)
		if !ok || !strings.HasPrefix(inv.Detail, tc.detail) {
			t.Errorf("%s: %v", *tc.ref.Expression, err)
		}
	}
	w.versions.fail = true
	if _, err := w.resolver.Resolve(t.Context(), w.acct, []stacksapi.Dependency{w.dependency(ref("vpc", "V", "value"))}); !errors.Is(err, errBroken) {
		t.Errorf("a failing state read: %v", err)
	}
	w.store.fail = true
	if _, err := w.resolver.Resolve(t.Context(), w.acct, []stacksapi.Dependency{w.dependency(ref("vpc", "V"))}); !errors.Is(err, errBroken) {
		t.Errorf("a failing outputs read: %v", err)
	}
	w.store.fail = false
	unbound := references.New(w.store)
	if _, err := unbound.Resolve(t.Context(), w.acct, []stacksapi.Dependency{w.dependency(ref("vpc", "V", "value"))}); !errors.Is(err, references.ErrNoEvaluator) {
		t.Errorf("an expression before BindExpressions: %v", err)
	}
	unknown, err := expr.NewRegistry(expr.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	unbound.BindExpressions(unknown)
	if _, err := unbound.Resolve(t.Context(), w.acct, []stacksapi.Dependency{w.dependency(ref("vpc", "V", "value"))}); !errors.Is(err, expr.ErrUnknownSurface) {
		t.Errorf("a registry without the surface: %v", err)
	}
	broken := &store{outputs: map[kernel.ULID]map[string]references.Output{w.net.ID: {
		"bad": {Name: "bad", Value: json.RawMessage(`{`), Run: kernel.NewULID()},
	}}}
	if _, err := references.New(broken).Resolve(t.Context(), w.acct, []stacksapi.Dependency{w.dependency(ref("bad", "B"))}); !strings.Contains(fmtErr(err), "net's output bad") {
		t.Errorf("an output that is not JSON: %v", err)
	}
}

func fmtErr(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
