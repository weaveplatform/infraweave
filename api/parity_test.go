package api_test

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/api"
	"github.com/weaveplatform/infraweave/internal/devtools/apiusage"
	"github.com/weaveplatform/infraweave/internal/devtools/specref"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// parityProduct is one product's parity inputs: its reference, embedded,
// and its baseline, which make parity-baseline rewrites.
type parityProduct struct {
	product   specref.Product
	reference []byte
}

var (
	deployParity = parityProduct{specref.Deploy, api.SpaceliftReference}
	flowsParity  = parityProduct{specref.Flows, api.FlowsReference}
)

func (p parityProduct) baseline(t *testing.T) *specref.ParityBaseline {
	t.Helper()
	data, err := repofiles.Read(t, filepath.Join("api", filepath.Base(p.product.Baseline)))
	if err != nil {
		t.Fatal(err)
	}
	b, err := specref.ReadParityBaseline(data)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func readRepo(t *testing.T, path string) []byte {
	t.Helper()
	data, err := repofiles.Read(t, path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// registers reads the rename table, which lists the reference names
// infraweave serves under another name, and the supersession register for
// the product.
//
// ref: decision 0001
func (p parityProduct) registers(t *testing.T) *specref.ParityRegisters {
	t.Helper()
	reg, err := specref.ReadParityRegisters(
		readRepo(t, "docs/data/renames.json"), readRepo(t, "docs/data/supersessions.json"), p.product.Name)
	if err != nil {
		t.Fatal(err)
	}
	return reg
}

// reasons reads what a baseline may accept a gap for.
func reasons(t *testing.T) *specref.ParityReasons {
	t.Helper()
	out, err := specref.ReadParityReasons(readRepo(t, "docs/implementation/plan.md"),
		readRepo(t, "docs/data/deviations.json"), readRepo(t, "docs/data/supersessions.json"))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// productUsage reads the product's source once for every test here: it type
// checks every package the server imports.
var productUsage struct {
	once sync.Once
	u    *apiusage.Usage
	err  error
}

func usage(t *testing.T) *apiusage.Usage {
	t.Helper()
	productUsage.once.Do(func() { productUsage.u, productUsage.err = apiusage.Read(repofiles.FS(t, ".")) })
	if productUsage.err != nil {
		t.Fatal(productUsage.err)
	}
	return productUsage.u
}

// input is the product's comparison with served in place of the API.
func (p parityProduct) input(t *testing.T, served []byte) specref.ParityInput {
	t.Helper()
	in := specref.ParityInput{
		Reference: p.reference, Served: served, Registers: p.registers(t), Usage: usage(t),
	}
	if p.product.Introspection != "" {
		in.Introspection = readRepo(t, filepath.Join(p.product.Dir, p.product.Introspection))
	}
	return in
}

func (p parityProduct) compare(t *testing.T, served []byte) *specref.ParityReport {
	t.Helper()
	return p.compareInput(t, p.input(t, served))
}

func (p parityProduct) compareInput(t *testing.T, in specref.ParityInput) *specref.ParityReport {
	t.Helper()
	r, err := p.product.Parity(in)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// checkParity fails on a breach of the parity rules (an unrecorded
// divergence, a served superseded operation), when the API lacks an
// operation, a handler, a field, an enum value or a field's value that the
// baseline does not accept, when the baseline accepts a gap the comparison
// no longer finds, and when it accepts one for a reason that does not hold.
//
// ref: decision 0016
func checkParity(t *testing.T, p parityProduct) {
	t.Helper()
	r := p.compare(t, api.Served)
	for _, s := range r.Failures {
		t.Errorf("parity failure: %s", s)
	}
	d := r.Diff(p.baseline(t), reasons(t))
	for _, s := range d.Regressions {
		t.Errorf("parity regression: %s", s)
	}
	for _, s := range d.Improvements {
		t.Errorf("parity improvement, apply with make parity-baseline: %s", s)
	}
	for _, s := range d.Refusals {
		t.Errorf("parity baseline refused: %s", s)
	}
	c := r.Counts()
	t.Logf("%d reference operations: %d served, %d served with divergence, %d superseded, "+
		"%d missing; %d infraweave-only",
		c.Reference, c.By[specref.OutcomeServed], c.By[specref.OutcomeDivergent],
		c.By[specref.OutcomeSuperseded], c.By[specref.OutcomeMissing], c.Only)
}

// TestUnitAPIParity checks the API against the Deploy reference.
func TestUnitAPIParity(t *testing.T) { checkParity(t, deployParity) }

// TestUnitFlowsParity checks the API against the Flows reference. The
// test-scenario operations wait on a product decision, which their group's
// note names.
//
// ref: PD-16
func TestUnitFlowsParity(t *testing.T) {
	checkParity(t, flowsParity)
	r := flowsParity.compare(t, api.Served)
	for _, group := range flowsParity.baseline(t).Accepted {
		for _, id := range group.Operations {
			op, _ := r.Operation(id)
			if op.Reference.Tag == "Flows Test Scenarios" && !strings.Contains(group.Note, "PD-16") {
				t.Errorf("%s is accepted as missing without naming PD-16: %q", id, group.Note)
			}
		}
	}
}

type document = map[string]any

func decodeServed(t *testing.T) (document, document) {
	t.Helper()
	var doc document
	if err := yaml.Unmarshal(api.Served, &doc); err != nil {
		t.Fatal(err)
	}
	paths, _ := doc["paths"].(document)
	return doc, paths
}

func encode(t *testing.T, doc document) []byte {
	t.Helper()
	out, err := yaml.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// stacksPath is the first path of the API that holds a Stacks
// operation, with the operationIds under it.
func stacksPath(t *testing.T, paths document) (string, []string) {
	t.Helper()
	for _, p := range slices.Sorted(maps.Keys(paths)) {
		item := paths[p].(document)
		for _, v := range item {
			op, ok := v.(document)
			if tags, _ := op["tags"].([]any); ok && slices.Contains(tags, any("Stacks")) {
				return p, operationIDs(item)
			}
		}
	}
	t.Fatal("the API has no Stacks path")
	return "", nil
}

// operationIDs lists the operationIds of a path item's operations.
func operationIDs(item document) []string {
	var out []string
	for _, v := range item {
		if op, ok := v.(document); ok {
			if id, ok := op["operationId"].(string); ok {
				out = append(out, id)
			}
		}
	}
	return out
}

func mentions(lines []string, id string) bool {
	return slices.ContainsFunc(
		lines,
		func(s string) bool { return strings.Contains(s, ": "+id+" ") },
	)
}

// TestUnitAPIParityChecks proves the parity test against the committed
// documents: dropping a served operation, serving a reference operation the
// baseline lists as missing, moving one and serving a superseded one each
// change its verdict.
func TestUnitAPIParityChecks(t *testing.T) {
	// Each case starts from a baseline that accepts the API as it is, so its
	// verdict is the case's own.
	baseline := deployParity.baseline(t)
	baseline = deployParity.compare(t, api.Served).Baseline(baseline)
	for i := range baseline.Accepted {
		if baseline.Accepted[i].Reason == "" {
			baseline.Accepted[i].Reason = "P18b"
		}
	}
	t.Run("removed operation is a regression", func(t *testing.T) {
		doc, paths := decodeServed(t)
		p, opIDs := stacksPath(t, paths)
		delete(paths, p)
		d := deployParity.compare(t, encode(t, doc)).Diff(baseline, reasons(t))
		for _, id := range opIDs {
			if !mentions(d.Regressions, id) {
				t.Errorf("removing %s does not name %s: %q", p, id, d.Regressions)
			}
		}
	})
	t.Run("served operation is an improvement until the baseline shrinks", func(t *testing.T) {
		var ref document
		if err := yaml.Unmarshal(api.SpaceliftReference, &ref); err != nil {
			t.Fatal(err)
		}
		doc, paths := decodeServed(t)
		listed := map[string]bool{}
		for _, group := range baseline.Accepted {
			for _, id := range group.Operations {
				listed[id] = true
			}
		}
		// The first reference path the API lacks whose operations the
		// baseline all lists as missing.
		refPaths := ref["paths"].(document)
		var added string
		var addedIDs []string
		for _, p := range slices.Sorted(maps.Keys(refPaths)) {
			opIDs := operationIDs(refPaths[p].(document))
			unlisted := slices.ContainsFunc(opIDs, func(id string) bool { return !listed[id] })
			if paths[p] == nil && len(opIDs) > 0 && !unlisted {
				paths[p], added, addedIDs = refPaths[p], p, opIDs
				break
			}
		}
		if added == "" {
			t.Fatal("the baseline lists no reference path as missing")
		}
		r := deployParity.compare(t, encode(t, doc))
		d := r.Diff(baseline, reasons(t))
		if slices.ContainsFunc(addedIDs, func(id string) bool { return mentions(d.Regressions, id) }) {
			t.Errorf("serving %s: %s", added, d.Text())
		}
		for _, id := range addedIDs {
			if !mentions(d.Improvements, id) {
				t.Errorf("serving %s does not name %s: %q", added, id, d.Improvements)
			}
		}
		if d := r.Diff(r.Baseline(baseline), reasons(t)); len(d.Regressions)+len(d.Improvements) != 0 {
			t.Errorf("the rewritten baseline still differs: %s", d.Text())
		}
	})
	t.Run("move fails until x-infraweave-divergence records it", func(t *testing.T) {
		doc, paths := decodeServed(t)
		p, opIDs := stacksPath(t, paths)
		paths["/moved"+p] = paths[p]
		delete(paths, p)
		r := deployParity.compare(t, encode(t, doc))
		for _, id := range opIDs {
			if !mentions(r.Failures, id) {
				t.Errorf("moving %s does not name %s: %q", p, id, r.Failures)
			}
		}
		for _, v := range paths["/moved"+p].(document) {
			if op, ok := v.(document); ok {
				recorded, _ := op["x-infraweave-divergence"].([]any)
				op["x-infraweave-divergence"] = append(recorded, specref.DivergencePath)
			}
		}
		r = deployParity.compare(t, encode(t, doc))
		if len(r.Failures) != 0 {
			t.Errorf("a recorded move fails: %q", r.Failures)
		}
		for _, id := range opIDs {
			if op, _ := r.Operation(id); op.Outcome != specref.OutcomeDivergent {
				t.Errorf("%s is %s, want served with divergence", id, op.Outcome)
			}
		}
		if d := r.Diff(baseline, reasons(t)); !d.Clean() {
			t.Errorf("a recorded move changes the baseline: %s", d.Text())
		}
	})
	t.Run("served superseded operation fails", func(t *testing.T) {
		_, paths := decodeServed(t)
		_, opIDs := stacksPath(t, paths)
		in := deployParity.input(t, api.Served)
		in.Registers.Superseded[opIDs[0]] = "SUP-99"
		r := deployParity.compareInput(t, in)
		if !slices.ContainsFunc(r.Failures, func(s string) bool {
			return strings.Contains(s, ": "+opIDs[0]+" ") &&
				strings.Contains(s, "is superseded by SUP-99")
		}) {
			t.Errorf("failures = %q", r.Failures)
		}
	})
}

// removable lists served fields the baseline accepts no loss of, in each
// direction, as schema and field.
var removable = []struct{ component, field, direction string }{
	{"Policy", "allowedActions", "response"},
	{"Run", "deletesStack", "response"},
	{"Stack", "destroyedByRun", "response"},
	{"GithubEnterpriseIntegrationUpdateRequest", "triggerRunPerCommit", "request"},
	{"StackConfigVendorOpenTofuInput", "lockfileReadonly", "request"},
}

// TestUnitAPIParityMembers proves the parity test sees what the API's own
// document and code hold: a field dropped from a schema, a value dropped
// from an enum, a handler lost and a field no code sets.
func TestUnitAPIParityMembers(t *testing.T) {
	baseline := deployParity.baseline(t)
	regressed := func(t *testing.T, in specref.ParityInput, name, how string) {
		t.Helper()
		d := deployParity.compareInput(t, in).Diff(baseline, reasons(t))
		if !slices.ContainsFunc(d.Regressions, func(s string) bool { return strings.Contains(s, name+" (") && strings.Contains(s, how) }) {
			t.Errorf("no regression says %s %s: %q", name, how, d.Regressions)
		}
	}
	schema := func(t *testing.T, doc document, name string) document {
		t.Helper()
		s, ok := doc["components"].(document)["schemas"].(document)[name].(document)
		if !ok {
			t.Fatalf("the API has no schema %s", name)
		}
		return s
	}
	for _, tc := range removable {
		t.Run(tc.component+"."+tc.field, func(t *testing.T) {
			doc, _ := decodeServed(t)
			props := schema(t, doc, tc.component)["properties"].(document)
			if props[tc.field] == nil {
				t.Fatalf("%s has no %s", tc.component, tc.field)
			}
			delete(props, tc.field)
			regressed(t, deployParity.input(t, encode(t, doc)), tc.direction+" field "+tc.component+"."+tc.field, "is not served")
		})
	}
	t.Run("enum value", func(t *testing.T) {
		doc, _ := decodeServed(t)
		state := schema(t, doc, "RunState")
		state["enum"] = slices.DeleteFunc(state["enum"].([]any), func(v any) bool { return v == "FINISHED" })
		regressed(t, deployParity.input(t, encode(t, doc)), "enum value RunState.FINISHED", "is not served")
	})
	t.Run("handler", func(t *testing.T) {
		in := deployParity.input(t, api.Served)
		in.Usage = &apiusage.Usage{Handled: maps.Clone(in.Usage.Handled), Unset: in.Usage.Unset}
		in.Usage.Handled["stackLock"] = false
		regressed(t, in, "stackLock", "is served without a handler")
	})
	t.Run("value", func(t *testing.T) {
		in := deployParity.input(t, api.Served)
		in.Usage = &apiusage.Usage{Handled: in.Usage.Handled, Unset: append(
			slices.Clone(in.Usage.Unset), apiusage.Unset{Type: "Stack", Field: "name", Operations: []string{"stack"}})}
		regressed(t, in, "response field Stack.name", "is set by no code")
	})
}

// TestUnitFlowsParityChecks proves the Flows parity test against the
// committed documents: an operation the baseline stops accepting is a
// regression, and serving one it accepts is an improvement until the
// baseline shrinks.
func TestUnitFlowsParityChecks(t *testing.T) {
	t.Run("unlisted missing operation is a regression", func(t *testing.T) {
		b := flowsParity.baseline(t)
		b.Accepted[0].Operations = slices.DeleteFunc(
			b.Accepted[0].Operations, func(id string) bool { return id == "listProjects" })
		d := flowsParity.compare(t, api.Served).Diff(b, reasons(t))
		if !mentions(d.Regressions, "listProjects") {
			t.Errorf("regressions = %q", d.Regressions)
		}
	})
	t.Run("served operation is an improvement", func(t *testing.T) {
		var ref document
		if err := yaml.Unmarshal(api.FlowsReference, &ref); err != nil {
			t.Fatal(err)
		}
		doc, paths := decodeServed(t)
		paths["/flows/projects"] = ref["paths"].(document)["/flows/projects"]
		d := flowsParity.compare(t, encode(t, doc)).Diff(flowsParity.baseline(t), reasons(t))
		want := "Flows Projects: listProjects is listed as missing, and is served now"
		if mentions(d.Regressions, "listProjects") || !slices.Contains(d.Improvements, want) {
			t.Errorf("diff = %s", d.Text())
		}
	})
}
