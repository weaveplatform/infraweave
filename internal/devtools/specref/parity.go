package specref

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"

	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/internal/devtools/apiusage"
	refgen "github.com/weaveplatform/infraweave/test/specref"
)

// Parity decides one of four outcomes for every reference operation:
// served, served with divergence, superseded or missing. A reference
// operation is matched with the served one that has its operationId, or the
// name the rename table gives it. The match is then compared by method,
// route and its query, header and cookie parameters; path parameters are
// compared as part of the route, and response headers are not compared. A
// match that product code does not handle answers 501, so its reference
// operation is missing. The bodies of a handled match are compared too, and
// each field or enum value they lack is a Gap, as is each response field
// product code gives no value. The API conventions (pagination, idempotency keys, rate limits)
// are recorded by the scaffolder, so the parameters they add are never a
// difference, and an operation that differs only by them is served.
//
// ref: decisions 0001, 0003 and 0016

// Untagged groups the operations, reference and served alike, that carry no
// tag.
const Untagged = "untagged"

// OrganizationTag is the served tag of infraweave's own organization
// operations, which no Spacelift product has. Like x-upstream: none, it puts
// an operation outside the parity surface.
const OrganizationTag = "Organization"

// The differences parity detects between a reference operation and its
// served match, as x-infraweave-divergence records them. A parameter
// difference is DivergenceParameter followed by the parameter's name.
const (
	DivergenceOperationID = "operationId"
	DivergenceMethod      = "method"
	DivergencePath        = "path"
	DivergenceParameter   = "parameter:"
)

// conventionParams are the parameters each API convention adds, keyed as
// ParityOperation.Params keys them.
//
// ref: decision 0003
var conventionParams = map[string][]string{
	ConventionPagination:  {"query cursor", "query limit"},
	ConventionIdempotency: {"header Idempotency-Key"},
	ConventionIfMatch:     {"header If-Match"},
}

var (
	ErrNoOperationID = errors.New("specref: operation has no operationId")
	ErrDuplicateOp   = errors.New("specref: operationId is defined twice")
	ErrRegister      = errors.New("specref: invalid register")
)

// Outcome is the parity verdict on one reference operation.
//
// ref: decision 0016
type Outcome string

const (
	OutcomeServed     Outcome = "served"
	OutcomeDivergent  Outcome = "served with divergence"
	OutcomeSuperseded Outcome = "superseded"
	OutcomeMissing    Outcome = "missing"
)

// Outcomes lists every outcome in the order the report prints them.
func Outcomes() []Outcome {
	return []Outcome{OutcomeServed, OutcomeDivergent, OutcomeSuperseded, OutcomeMissing}
}

// ParityOperation is one operation of a spec, identified by its operationId
// and its route.
type ParityOperation struct {
	OperationID string
	Method      string // upper case, as a route prints it
	Path        string
	Tag         string // the first tag, or Untagged
	// Designed marks a served operation outside the parity surface: one with
	// x-upstream: none, designed by infraweave where no upstream client
	// reaches, or one under OrganizationTag. It is never matched with a
	// reference operation, so it is infraweave-only even on a reference
	// route.
	Designed bool
	// Params holds the query, header and cookie parameters, keyed by "in
	// name", each with whether it is required.
	Params map[string]bool
	// Divergence is the operation's x-infraweave-divergence.
	Divergence []string
	// RootField is the GraphQL root field a Deploy reference operation
	// projects, which ties it to the Terraform provider's calls.
	RootField string

	node ymap
}

// Route is "METHOD /path", the form the report and the baseline print.
func (o ParityOperation) Route() string { return o.Method + " " + o.Path }

// pathKey ignores path parameter names: renaming {id} to {stackId} changes
// no request a client sends, so it does not move the route.
func pathKey(p string) string { return pathParam.ReplaceAllString(p, "{}") }

// pathParam matches a path parameter and captures its name.
var pathParam = regexp.MustCompile(`\{([^}]+)\}`)

// OperationParity is the outcome for one reference operation. Served is its
// served match, absent when the outcome is missing, or superseded and not
// served. Differences are those parity detects; Supersession is the
// supersessions register record that leaves the operation out.
type OperationParity struct {
	Reference    ParityOperation
	Outcome      Outcome
	Served       *ParityOperation
	Differences  []string
	Supersession string
	// Unhandled marks a match that answers 501: the served document
	// declares it and no product code handles it.
	Unhandled bool
}

// TagParity is the comparison for one tag. Reference operations are filed
// under the reference's tag and infraweave-only operations under the served
// one, so a tag the reference lacks holds only Only.
type TagParity struct {
	Tag        string
	Operations []OperationParity
	Only       []ParityOperation
}

// Count counts the tag's reference operations with outcome o.
func (t TagParity) Count(o Outcome) int {
	n := 0
	for _, op := range t.Operations {
		if op.Outcome == o {
			n++
		}
	}
	return n
}

// ParityReport is the whole comparison, one TagParity per tag in name order.
// Failures are the breaches of the parity rules, such as an unrecorded or
// stale divergence or a served superseded operation, sorted: each fails the
// check whatever the baseline accepts.
//
// ref: decision 0016
type ParityReport struct {
	Tags     []TagParity
	Failures []string
	// Gaps are the members the served operations lack, and the infraweave-only
	// operations no product code handles, by kind and name.
	Gaps []Gap
}

// ParityCounts totals a report.
type ParityCounts struct {
	Reference, Only int
	By              map[Outcome]int
}

// Counts totals the report over every tag.
func (r *ParityReport) Counts() ParityCounts {
	c := ParityCounts{By: map[Outcome]int{}}
	for _, t := range r.Tags {
		c.Reference += len(t.Operations)
		c.Only += len(t.Only)
		for _, o := range Outcomes() {
			c.By[o] += t.Count(o)
		}
	}
	return c
}

// Operation is the outcome for the reference operation id, or false when the
// reference has none.
func (r *ParityReport) Operation(id string) (OperationParity, bool) {
	for _, t := range r.Tags {
		for _, op := range t.Operations {
			if op.Reference.OperationID == id {
				return op, true
			}
		}
	}
	return OperationParity{}, false
}

// ParityRegisters are the registers parity reads beside the two documents.
// The zero value renames and supersedes nothing.
type ParityRegisters struct {
	// Renames maps a reference identifier to the one infraweave serves:
	// the rename table's identifier rows that name no schema and no
	// wildcard.
	//
	// ref: decision 0001
	Renames map[string]string
	// Members maps a renamed field or enum value, as its schema's name, a
	// dot and its reference name, to the name infraweave serves.
	Members map[string]string
	// Superseded maps each of the product's reference operationIds that a
	// superseded record lists to that record's id.
	Superseded map[string]string
	// SupersededMembers does the same for the fields and enum values,
	// Type.member, that a superseded record lists.
	SupersededMembers map[string]string
}

// ReadParityRegisters reads docs/data/renames.json and
// docs/data/supersessions.json for product: only the supersessions' entries
// prefixed "<product>:" are the product's.
func ReadParityRegisters(renames, supersessions []byte, product string) (*ParityRegisters, error) {
	var rn struct {
		Records []struct {
			Kind       string `json:"kind"`
			Schema     string `json:"schema"`
			Reference  string `json:"reference"`
			Infraweave string `json:"infraweave"`
		} `json:"records"`
	}
	if err := json.Unmarshal(renames, &rn); err != nil {
		return nil, fmt.Errorf("%w: renames: %w", ErrRegister, err)
	}
	var sup struct {
		Records []struct {
			ID         string   `json:"id"`
			Treatment  string   `json:"treatment"`
			Operations []string `json:"operations"`
			Fields     []string `json:"fields"`
			EnumValues []string `json:"enumValues"`
		} `json:"records"`
	}
	if err := json.Unmarshal(supersessions, &sup); err != nil {
		return nil, fmt.Errorf("%w: supersessions: %w", ErrRegister, err)
	}
	reg := &ParityRegisters{
		Renames: map[string]string{}, Members: map[string]string{},
		Superseded: map[string]string{}, SupersededMembers: map[string]string{},
	}
	for _, r := range rn.Records {
		switch {
		case r.Kind != "identifier" || strings.Contains(r.Reference, "*"):
		case r.Schema != "":
			reg.Members[r.Schema+"."+r.Reference] = r.Infraweave
		default:
			reg.Renames[r.Reference] = r.Infraweave
		}
	}
	for _, r := range sup.Records {
		if r.Treatment != "superseded" {
			continue
		}
		for _, op := range r.Operations {
			if id, ok := strings.CutPrefix(op, product+":"); ok {
				reg.Superseded[id] = r.ID
			}
		}
		// Only Deploy's schema has members the register names.
		if product == Deploy.Name {
			for _, m := range slices.Concat(r.Fields, r.EnumValues) {
				reg.SupersededMembers[m] = r.ID
			}
		}
	}
	return reg, nil
}

// renameID is the operationId infraweave serves for a reference one.
func (reg *ParityRegisters) renameID(id string) string {
	if to, ok := reg.Renames[id]; ok {
		return to
	}
	return id
}

// renameMember is the name infraweave serves for the member name of the
// reference schema owner.
func (reg *ParityRegisters) renameMember(owner, name string) string {
	if to, ok := reg.Members[owner+"."+name]; ok {
		return to
	}
	return reg.renameID(name)
}

// referenceID is the reference's name for a served identifier.
func (reg *ParityRegisters) referenceID(id string) string {
	for from, to := range reg.Renames {
		if to == id {
			return from
		}
	}
	return id
}

// renamePath applies every path rename to p. A rename names whole segments,
// so /spacelift renames /spacelift/x but not /spacelift-intelligence; the
// longest rename applies first.
func (reg *ParityRegisters) renamePath(p string) string {
	var from []string
	for k := range reg.Renames {
		if strings.HasPrefix(k, "/") {
			from = append(from, k)
		}
	}
	slices.SortFunc(from, func(a, b string) int { return len(b) - len(a) })
	for _, k := range from {
		var out strings.Builder
		rest := p
		for {
			i := strings.Index(rest, k)
			if i < 0 {
				out.WriteString(rest)
				break
			}
			end := i + len(k)
			if end == len(rest) || rest[end] == '/' {
				out.WriteString(rest[:i] + reg.Renames[k])
			} else {
				out.WriteString(rest[:end])
			}
			rest = rest[end:]
		}
		p = out.String()
	}
	return p
}

// ParityOperations lists every operation of an OpenAPI document, sorted by
// operationId. Every operation needs a unique operationId, since that is
// what parity matches on.
func ParityOperations(data []byte) ([]ParityOperation, error) {
	doc, err := readSpec(data)
	if err != nil {
		return nil, err
	}
	return doc.operations()
}

func readSpec(data []byte) (*spec, error) {
	var doc struct {
		Paths      map[string]ymap            `yaml:"paths"`
		Components map[string]map[string]ymap `yaml:"components"`
	}
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("specref: parse spec: %w", err)
	}
	return &spec{paths: doc.Paths, components: doc.Components, shapes: map[string]*shape{}}, nil
}

func (s *spec) operations() ([]ParityOperation, error) {
	var out []ParityOperation
	seen := map[string]string{}
	for _, p := range sortedKeys(s.paths) {
		item := s.paths[p]
		for _, m := range methods {
			op, ok := item[m].(ymap)
			if !ok {
				continue
			}
			o := ParityOperation{Method: strings.ToUpper(m), Path: p, Tag: Untagged, node: op}
			o.OperationID, _ = op["operationId"].(string)
			if o.OperationID == "" {
				return nil, fmt.Errorf("%w: %s", ErrNoOperationID, o.Route())
			}
			if prev, dup := seen[o.OperationID]; dup {
				return nil, fmt.Errorf(
					"%w: %s at %s and %s",
					ErrDuplicateOp,
					o.OperationID,
					prev,
					o.Route(),
				)
			}
			seen[o.OperationID] = o.Route()
			if ts := tags(op); len(ts) > 0 {
				o.Tag = ts[0]
			}
			o.Designed = op["x-upstream"] == "none" || o.Tag == OrganizationTag
			o.Params = params(s.components["parameters"], item["parameters"], op["parameters"])
			o.Divergence = tags(ymap{"tags": op["x-infraweave-divergence"]})
			if g, ok := op["x-graphql"].(ymap); ok &&
				(g["type"] == "Query" || g["type"] == "Mutation") {
				o.RootField, _ = g["field"].(string)
			}
			out = append(out, o)
		}
	}
	slices.SortFunc(
		out,
		func(a, b ParityOperation) int { return strings.Compare(a.OperationID, b.OperationID) },
	)
	return out, nil
}

// params collects the non-path parameters of a path item and an operation,
// resolving references to the document's parameter components. An
// operation's parameter replaces the path item's of the same name and
// location, as OpenAPI says.
func params(components map[string]ymap, lists ...any) map[string]bool {
	out := map[string]bool{}
	for _, list := range lists {
		items, _ := list.([]any)
		for _, it := range items {
			p, _ := it.(ymap)
			if ref, ok := p["$ref"].(string); ok {
				p = components[strings.TrimPrefix(ref, componentsPrefix+"parameters/")]
			}
			in, _ := p["in"].(string)
			name, _ := p["name"].(string)
			if in == "" || in == "path" || name == "" {
				continue
			}
			required, _ := p["required"].(bool)
			out[in+" "+name] = required
		}
	}
	return out
}

// ParityInput is what a comparison reads.
type ParityInput struct {
	// Reference and Served are the two OpenAPI documents.
	Reference, Served []byte
	// Introspection is the GraphQL introspection response Reference
	// projects, which says what is deprecated and holds the fields the
	// projection omits. Empty for a product without one.
	Introspection []byte
	// Registers rename and supersede; nil does neither.
	Registers *ParityRegisters
	// Usage is what product code does with Served; nil takes every served
	// operation as handled and every response field as set.
	Usage *apiusage.Usage
}

// compareParity decides the outcome of every reference operation over the
// served operations whose tag owns accepts, or all of them when owns is nil.
func compareParity(in ParityInput, owns func(tag string) bool) (*ParityReport, error) {
	reg, usage := in.Registers, in.Usage
	if reg == nil {
		reg = &ParityRegisters{}
	}
	refSpec, refOps, err := readOperations(in.Reference)
	if err != nil {
		return nil, fmt.Errorf("reference: %w", err)
	}
	servedSpec, servedOps, err := readOperations(in.Served)
	if err != nil {
		return nil, fmt.Errorf("served: %w", err)
	}
	if len(in.Introspection) > 0 {
		if refSpec.graph, err = refgen.ParseIntrospection(in.Introspection); err != nil {
			return nil, fmt.Errorf("reference: %w", err)
		}
	}
	bodies := shapes{reference: refSpec, served: servedSpec, reg: reg, handled: map[string]bool{}, gaps: map[string]*Gap{}}
	for _, o := range servedOps {
		answered := !unhandled(usage, o.OperationID)
		bodies.handled[o.OperationID], bodies.handled[o.Route()] = answered, answered
	}
	if owns != nil {
		servedOps = slices.DeleteFunc(
			servedOps,
			func(o ParityOperation) bool { return !owns(o.Tag) },
		)
	}
	byID := map[string]ParityOperation{}
	for _, o := range servedOps {
		if !o.Designed {
			byID[o.OperationID] = o
		}
	}
	groups := map[string]*TagParity{}
	group := func(tag string) *TagParity {
		if groups[tag] == nil {
			groups[tag] = &TagParity{Tag: tag}
		}
		return groups[tag]
	}
	rep := &ParityReport{}
	matched := map[string]bool{}
	for _, r := range refOps {
		s, ok := byID[reg.renameID(r.OperationID)]
		if !ok {
			s, ok = byID[r.OperationID]
		}
		op := OperationParity{Reference: r, Outcome: OutcomeMissing}
		if ok {
			matched[s.OperationID] = true
			op.Served = &s
			var unrecorded, stale []string
			op.Differences, unrecorded, stale = differences(r, s, reg)
			op.Outcome = OutcomeServed
			if len(op.Differences) > 0 || slices.ContainsFunc(s.Divergence, notConvention) {
				op.Outcome = OutcomeDivergent
			}
			if op.Unhandled = unhandled(usage, s.OperationID); op.Unhandled {
				op.Outcome = OutcomeMissing
			} else if _, sup := reg.Superseded[r.OperationID]; !sup {
				bodies.operation(r.OperationID, r.node, s.node)
			}
			at := fmt.Sprintf("%s: %s (%s) is served as %s (%s)",
				r.Tag, r.OperationID, r.Route(), s.OperationID, s.Route())
			if len(unrecorded) > 0 {
				rep.Failures = append(rep.Failures, fmt.Sprintf(
					"%s, and differs in %s without recording it in x-infraweave-divergence",
					at, strings.Join(unrecorded, ", ")))
			}
			if len(stale) > 0 {
				rep.Failures = append(rep.Failures, fmt.Sprintf(
					"%s, and its x-infraweave-divergence records %s, which it does not differ in",
					at, strings.Join(stale, ", ")))
			}
		}
		if sup, ok := reg.Superseded[r.OperationID]; ok {
			op.Supersession = sup
			if op.Served != nil {
				rep.Failures = append(rep.Failures, fmt.Sprintf(
					"%s: %s (%s) is superseded by %s, and is served as %s (%s)",
					r.Tag, r.OperationID, r.Route(), sup,
					op.Served.OperationID, op.Served.Route()))
			}
			op.Outcome = OutcomeSuperseded
		}
		g := group(r.Tag)
		g.Operations = append(g.Operations, op)
	}
	owned := map[string]bool{}
	for _, s := range servedOps {
		owned[s.OperationID] = true
		if !matched[s.OperationID] {
			g := group(s.Tag)
			g.Only = append(g.Only, s)
			if unhandled(usage, s.OperationID) {
				bodies.add(Gap{Kind: GapOperation, Name: s.OperationID})
			}
		}
	}
	if usage != nil {
		for _, u := range usage.Unset {
			ops := slices.DeleteFunc(slices.Clone(u.Operations), func(id string) bool { return !owned[id] })
			if len(ops) > 0 {
				bodies.add(Gap{
					Kind: GapUnsetField, Name: u.Name(), Value: u.Value, Operations: ops,
					Retired: bodies.retiredField(u.Name()),
				})
			}
		}
	}
	for _, tag := range sortedKeys(groups) {
		rep.Tags = append(rep.Tags, *groups[tag])
	}
	slices.Sort(rep.Failures)
	rep.Gaps = bodies.sorted()
	return rep, nil
}

func readOperations(data []byte) (*spec, []ParityOperation, error) {
	s, err := readSpec(data)
	if err != nil {
		return nil, nil, err
	}
	ops, err := s.operations()
	return s, ops, err
}

// unhandled reports whether usage shows no product code answers id.
func unhandled(usage *apiusage.Usage, id string) bool {
	if usage == nil {
		return false
	}
	handled, declared := usage.Handled[id]
	return declared && !handled
}

func notConvention(name string) bool {
	switch name {
	case ConventionPagination, ConventionIdempotency, ConventionRateLimit,
		ConventionIfMatch, ConventionMergePatch:
		return false
	}
	return true
}

// detectable reports whether parity detects the difference name, so that a
// record of it that no difference needs is stale. Other recorded names, such
// as a response-shape divergence, are beyond what parity compares.
func detectable(name string) bool {
	return name == DivergenceMethod || name == DivergencePath ||
		strings.HasPrefix(name, DivergenceParameter)
}

// differences compares a reference operation with its served match. It
// returns every difference, the ones neither the rename table nor
// x-infraweave-divergence records, and the recorded detectable ones that do
// not occur.
func differences(r, s ParityOperation, reg *ParityRegisters) (all, unrecorded, stale []string) {
	recorded := map[string]bool{}
	for _, d := range s.Divergence {
		recorded[d] = true
	}
	renamed := map[string]bool{}
	if s.OperationID != r.OperationID {
		all = append(all, DivergenceOperationID)
		renamed[DivergenceOperationID] = true
	}
	if s.Method != r.Method {
		all = append(all, DivergenceMethod)
	}
	if pathKey(s.Path) != pathKey(r.Path) {
		all = append(all, DivergencePath)
		renamed[DivergencePath] = pathKey(s.Path) == pathKey(reg.renamePath(r.Path))
	}
	excused := map[string]bool{}
	for _, d := range s.Divergence {
		for _, p := range conventionParams[d] {
			excused[p] = true
		}
	}
	keys := map[string]bool{}
	for k := range r.Params {
		keys[k] = true
	}
	for k := range s.Params {
		keys[k] = true
	}
	for _, k := range sortedKeys(keys) {
		req, inRef := r.Params[k]
		sreq, inServed := s.Params[k]
		if !inRef && excused[k] {
			continue
		}
		if inRef != inServed || req != sreq {
			_, name, _ := strings.Cut(k, " ")
			all = append(all, DivergenceParameter+name)
		}
	}
	for _, d := range all {
		if !renamed[d] && !recorded[d] {
			unrecorded = append(unrecorded, d)
		}
	}
	for _, d := range s.Divergence {
		if detectable(d) && !slices.Contains(all, d) {
			stale = append(stale, d)
		}
	}
	return all, unrecorded, stale
}

// Text renders the totals and a table of counts by tag.
func (r *ParityReport) Text() string {
	var b bytes.Buffer
	c := r.Counts()
	fmt.Fprintf(
		&b,
		"Parity with the reference: %d reference operations: %d served, %d served with divergence, %d superseded, %d missing; %d infraweave-only.\n\n",
		c.Reference,
		c.By[OutcomeServed],
		c.By[OutcomeDivergent],
		c.By[OutcomeSuperseded],
		c.By[OutcomeMissing],
		c.Only,
	)
	width := len("Total")
	for _, t := range r.Tags {
		width = max(width, len(t.Tag))
	}
	// Tags read left-aligned and counts right-aligned under their headings.
	row := func(tag string, n ...int) {
		fmt.Fprintf(&b, "%-*s  %9d  %6d  %9d  %10d  %7d  %15d\n",
			width, tag, n[0], n[1], n[2], n[3], n[4], n[5])
	}
	fmt.Fprintf(&b, "%-*s  Reference  Served  Divergent  Superseded  Missing  Infraweave-only\n",
		width, "Tag")
	for _, t := range r.Tags {
		row(t.Tag, len(t.Operations), t.Count(OutcomeServed), t.Count(OutcomeDivergent),
			t.Count(OutcomeSuperseded), t.Count(OutcomeMissing), len(t.Only))
	}
	row("Total", c.Reference, c.By[OutcomeServed], c.By[OutcomeDivergent],
		c.By[OutcomeSuperseded], c.By[OutcomeMissing], c.Only)
	fmt.Fprintf(&b, "\nThe operations served lack %d request fields, %d response fields and %d enum values; "+
		"%d response fields have no value of their own.\n",
		r.gaps(GapRequestField), r.gaps(GapResponseField), r.gaps(GapEnumValue), r.gaps(GapUnsetField))
	if len(r.Failures) > 0 {
		fmt.Fprintf(&b, "\nFailures (%d):\n", len(r.Failures))
		for _, f := range r.Failures {
			fmt.Fprintf(&b, "failure: %s\n", f)
		}
	}
	return b.String()
}

func (r *ParityReport) gaps(kind GapKind) int {
	n := 0
	for _, g := range r.Gaps {
		if g.Kind == kind {
			n++
		}
	}
	return n
}

// Listing renders every operation of each tag with its outcome, then every
// gap.
func (r *ParityReport) Listing() string {
	var b bytes.Buffer
	for _, t := range r.Tags {
		fmt.Fprintf(&b, "\n%s\n", t.Tag)
		ow := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
		for _, o := range Outcomes() {
			for _, op := range t.Operations {
				if op.Outcome != o {
					continue
				}
				detail := op.Reference.Route()
				switch {
				case o == OutcomeSuperseded:
					detail += " (" + op.Supersession + ")"
				case op.Unhandled:
					detail += ", served without a handler"
				case op.Served != nil && o == OutcomeDivergent:
					detail += fmt.Sprintf(", served as %s %s: %s", op.Served.OperationID,
						op.Served.Route(), strings.Join(divergences(op), ", "))
				}
				fmt.Fprintf(ow, "  %s\t%s\t%s\n", o, op.Reference.OperationID, detail)
			}
		}
		for _, o := range t.Only {
			fmt.Fprintf(ow, "  infraweave-only\t%s\t%s\n", o.OperationID, o.Route())
		}
		_ = ow.Flush()
	}
	if len(r.Gaps) > 0 {
		b.WriteString("\nGaps\n")
		for _, g := range r.Gaps {
			fmt.Fprintf(&b, "  %s\n", g.Text())
		}
	}
	return b.String()
}

// divergences lists what makes a served operation divergent: the detected
// differences and every recorded divergence that is not a convention.
func divergences(op OperationParity) []string {
	out := slices.Clone(op.Differences)
	for _, d := range op.Served.Divergence {
		if notConvention(d) && !slices.Contains(out, d) {
			out = append(out, d)
		}
	}
	return out
}
