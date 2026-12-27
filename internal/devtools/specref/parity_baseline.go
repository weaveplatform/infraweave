package specref

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/apiusage"
)

// ErrBaseline is returned for a baseline that cannot be read.
var ErrBaseline = errors.New("specref: invalid parity baseline")

// ReasonDeprecated accepts a member the reference's snapshot marks
// deprecated or disabled. Diff checks the mark, so the baseline cannot claim
// it for a live member.
const ReasonDeprecated = "deprecated"

// ParityBaseline is a product's api/parity-baseline.<product>.json: the gaps
// the parity check accepts, grouped by the reason each is accepted for.
type ParityBaseline struct {
	Accepted []AcceptedGaps `json:"accepted"`
	// Constant explains, by Type.field, each response field that product
	// code deliberately gives one value or none.
	Constant map[string]string `json:"constant,omitempty"`
}

// AcceptedGaps are the gaps one reason accepts. Reason is a phase of the
// implementation plan that is not done, a deviation, a supersession or
// ReasonDeprecated; Note says what the reference alone does not.
type AcceptedGaps struct {
	Reason         string   `json:"reason"`
	Note           string   `json:"note,omitempty"`
	Operations     []string `json:"operations,omitempty"`
	RequestFields  []string `json:"requestFields,omitempty"`
	ResponseFields []string `json:"responseFields,omitempty"`
	EnumValues     []string `json:"enumValues,omitempty"`
	UnsetFields    []string `json:"unsetFields,omitempty"`
}

// names is the member that lists kind's gaps.
func (a *AcceptedGaps) names(kind GapKind) *[]string {
	switch kind {
	case GapOperation:
		return &a.Operations
	case GapRequestField:
		return &a.RequestFields
	case GapResponseField:
		return &a.ResponseFields
	case GapEnumValue:
		return &a.EnumValues
	}
	return &a.UnsetFields
}

// gapKinds lists every kind in the order the baseline holds them.
func gapKinds() []GapKind {
	return []GapKind{GapOperation, GapRequestField, GapResponseField, GapEnumValue, GapUnsetField}
}

// entries maps each gap the baseline names, by its key, to its group's
// index, with constantEntry for one listed as constant.
func (b *ParityBaseline) entries() (map[string]int, error) {
	out := map[string]int{}
	add := func(kind GapKind, name string, group int) error {
		k := Gap{Kind: kind, Name: name}.key()
		if _, dup := out[k]; dup {
			return fmt.Errorf("%w: %s is listed twice", ErrBaseline, k)
		}
		out[k] = group
		return nil
	}
	for i := range b.Accepted {
		for _, kind := range gapKinds() {
			for _, name := range *b.Accepted[i].names(kind) {
				if err := add(kind, name, i); err != nil {
					return nil, err
				}
			}
		}
	}
	for _, name := range sortedKeys(b.Constant) {
		if err := add(GapUnsetField, name, constantEntry); err != nil {
			return nil, err
		}
	}
	return out, nil
}

const constantEntry = -1

// ReadParityBaseline decodes a baseline. It rejects an unknown member, which
// would otherwise be dropped unread, and a gap listed twice, which would
// leave it unclear which reason accepts it.
func ReadParityBaseline(data []byte) (*ParityBaseline, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var b ParityBaseline
	if err := dec.Decode(&b); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	if _, err := b.entries(); err != nil {
		return nil, err
	}
	return &b, nil
}

// open lists every gap of the report: the missing operations and the
// members the served ones lack.
func (r *ParityReport) open() []Gap {
	var out []Gap
	for _, t := range r.Tags {
		for _, op := range t.Operations {
			if op.Outcome == OutcomeMissing {
				out = append(out, Gap{Kind: GapOperation, Name: op.Reference.OperationID})
			}
		}
	}
	return append(out, r.Gaps...)
}

// Baseline is prev with the gaps that are closed removed and the new ones
// added: a retired member to ReasonDeprecated's group and any other to a
// group with no reason, which Diff refuses until someone gives it one.
func (r *ParityReport) Baseline(prev *ParityBaseline) *ParityBaseline {
	if prev == nil {
		prev = &ParityBaseline{}
	}
	open := map[string]bool{}
	for _, g := range r.open() {
		open[g.key()] = true
	}
	b := &ParityBaseline{}
	listed := map[string]bool{}
	for _, group := range prev.Accepted {
		for _, kind := range gapKinds() {
			names := group.names(kind)
			var kept []string
			for _, name := range *names {
				if k := (Gap{Kind: kind, Name: name}).key(); open[k] {
					kept = append(kept, name)
					listed[k] = true
				}
			}
			*names = kept
		}
		b.Accepted = append(b.Accepted, group)
	}
	for name, why := range prev.Constant {
		if k := (Gap{Kind: GapUnsetField, Name: name}).key(); open[k] {
			if b.Constant == nil {
				b.Constant = map[string]string{}
			}
			b.Constant[name] = why
			listed[k] = true
		}
	}
	for _, g := range r.open() {
		if listed[g.key()] {
			continue
		}
		reason := ""
		if g.Retired {
			reason = ReasonDeprecated
		}
		names := b.group(reason).names(g.Kind)
		*names = append(*names, g.Name)
	}
	b.Accepted = slices.DeleteFunc(b.Accepted, func(a AcceptedGaps) bool {
		empty := true
		for _, kind := range gapKinds() {
			names := *a.names(kind)
			slices.Sort(names)
			empty = empty && len(names) == 0
		}
		return empty
	})
	return b
}

// group is the group of reason, added at the end when there is none.
func (b *ParityBaseline) group(reason string) *AcceptedGaps {
	i := slices.IndexFunc(b.Accepted, func(a AcceptedGaps) bool { return a.Reason == reason })
	if i < 0 {
		i = len(b.Accepted)
		b.Accepted = append(b.Accepted, AcceptedGaps{Reason: reason})
	}
	return &b.Accepted[i]
}

// JSON encodes the baseline as the committed file holds it.
func (b *ParityBaseline) JSON() []byte {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetIndent("", "  ")
	// A note is prose, so & and < stay as written rather than escaped.
	enc.SetEscapeHTML(false)
	// Strings, slices and a string-keyed map always encode.
	_ = enc.Encode(b)
	return out.Bytes()
}

// ParityReasons are the reasons a baseline may give: the plan's phases,
// each with whether it is done, and the ids of the deviations and of the
// superseded records.
type ParityReasons struct {
	Phases     map[string]bool
	Deviations map[string]bool
	Superseded map[string]bool
}

var (
	// phaseRow is a row of the plan's build status table, whose second cell
	// is the phase's status.
	phaseRow  = regexp.MustCompile(`(?m)^\| (P\d+[a-z]?) [^|]*\| ([^|]+) \|`)
	phaseName = regexp.MustCompile(`^P\d+[a-z]?$`)
)

// ReadParityReasons reads the reasons from docs/implementation/plan.md,
// docs/data/deviations.json and docs/data/supersessions.json.
func ReadParityReasons(plan, deviations, supersessions []byte) (*ParityReasons, error) {
	out := &ParityReasons{
		Phases: map[string]bool{}, Deviations: map[string]bool{}, Superseded: map[string]bool{},
	}
	for _, m := range phaseRow.FindAllSubmatch(plan, -1) {
		out.Phases[string(m[1])] = string(m[2]) == "Done"
	}
	if len(out.Phases) == 0 {
		return nil, fmt.Errorf("%w: the plan has no build status rows", ErrRegister)
	}
	type register struct {
		Records []struct {
			ID        string `json:"id"`
			Treatment string `json:"treatment"`
		} `json:"records"`
	}
	var dev, sup register
	if err := json.Unmarshal(deviations, &dev); err != nil {
		return nil, fmt.Errorf("%w: deviations: %w", ErrRegister, err)
	}
	if err := json.Unmarshal(supersessions, &sup); err != nil {
		return nil, fmt.Errorf("%w: supersessions: %w", ErrRegister, err)
	}
	for _, r := range dev.Records {
		out.Deviations[r.ID] = true
	}
	for _, r := range sup.Records {
		if r.Treatment == "superseded" {
			out.Superseded[r.ID] = true
		}
	}
	return out, nil
}

// refuse says why reason accepts nothing, or "" when it may accept a gap.
func (p *ParityReasons) refuse(reason string) string {
	done, phase := p.Phases[reason]
	switch {
	case reason == ReasonDeprecated, p.Deviations[reason], p.Superseded[reason], phase && !done:
		return ""
	case phase:
		return reason + " is done"
	case reason == "":
		return "its group gives no reason"
	case phaseName.MatchString(reason):
		return "the plan has no phase " + reason
	}
	return reason + " is no phase, deviation or supersession"
}

// ParityDiff is how a report differs from a baseline. Regressions are gaps
// the baseline does not list. Improvements are entries the report no longer
// needs: the gap is closed, or gone from the reference. Refusals are entries
// whose reason accepts nothing. Each fails the check: a regression until the
// gap is closed or the baseline accepts it, an improvement until make
// parity-baseline shrinks the baseline, a refusal until the entry has a
// reason that holds.
type ParityDiff struct {
	Regressions  []string
	Improvements []string
	Refusals     []string
}

// Clean reports whether the baseline accepts the report exactly.
func (d ParityDiff) Clean() bool {
	return len(d.Regressions) == 0 && len(d.Improvements) == 0 && len(d.Refusals) == 0
}

// Diff compares the report with the baseline b, whose reasons must be among
// reasons.
func (r *ParityReport) Diff(b *ParityBaseline, reasons *ParityReasons) ParityDiff {
	var d ParityDiff
	// ReadParityBaseline refuses a gap listed twice, the only error.
	listed, _ := b.entries()
	open := map[string]Gap{}
	for _, g := range r.open() {
		open[g.key()] = g
		if _, ok := listed[g.key()]; !ok && g.Kind != GapOperation {
			d.Regressions = append(d.Regressions, g.Text()+", and the baseline does not list it")
		}
	}
	for _, t := range r.Tags {
		for _, op := range t.Operations {
			id := op.Reference.OperationID
			if _, ok := listed[Gap{Kind: GapOperation, Name: id}.key()]; ok || op.Outcome != OutcomeMissing {
				continue
			}
			how := "is missing"
			if op.Unhandled {
				how = "is served without a handler"
			}
			d.Regressions = append(d.Regressions, fmt.Sprintf(
				"%s: %s (%s) %s, and the baseline does not list it", t.Tag, id, op.Reference.Route(), how))
		}
	}
	for _, g := range r.Gaps {
		if _, ok := listed[g.key()]; g.Kind == GapOperation && !ok {
			d.Regressions = append(d.Regressions, fmt.Sprintf(
				"%s is served without a handler, and the baseline does not list it", g.Name))
		}
	}
	for k, group := range listed {
		g, ok := open[k]
		switch {
		case !ok:
			d.Improvements = append(d.Improvements, r.closed(k))
		case group == constantEntry:
			if b.Constant[g.Name] == "" {
				d.Refusals = append(d.Refusals, k+" is listed as constant, and nothing says why")
			}
		default:
			reason := b.Accepted[group].Reason
			if why := reasons.refuse(reason); why != "" {
				d.Refusals = append(d.Refusals, k+" is accepted for nothing: "+why)
			} else if reason == ReasonDeprecated && !g.Retired {
				d.Refusals = append(d.Refusals, k+" is accepted as deprecated, and the reference does not mark it so")
			}
		}
	}
	slices.Sort(d.Regressions)
	slices.Sort(d.Improvements)
	slices.Sort(d.Refusals)
	return d
}

// closed says why the entry k is stale.
func (r *ParityReport) closed(k string) string {
	if id, ok := strings.CutPrefix(k, string(GapOperation)+" "); ok {
		if op, ok := r.Operation(id); ok {
			return fmt.Sprintf("%s: %s is listed as missing, and is %s now", op.Reference.Tag, id, op.Outcome)
		}
		return id + " is listed as missing, and is no operation that lacks a handler now"
	}
	return k + " is listed, and is no gap now"
}

// Text renders the diff for a reader who must act on it.
func (d ParityDiff) Text() string {
	if d.Clean() {
		return "The baseline accepts the report exactly.\n"
	}
	var b strings.Builder
	for _, s := range d.Regressions {
		fmt.Fprintf(&b, "regression: %s\n", s)
	}
	for _, s := range d.Improvements {
		fmt.Fprintf(&b, "improvement (apply with make parity-baseline): %s\n", s)
	}
	for _, s := range d.Refusals {
		fmt.Fprintf(&b, "refused: %s\n", s)
	}
	return b.String()
}

// ParityFiles names the inputs of a parity run. Product scopes the served
// operations to its own tags; the zero Product compares them all.
type ParityFiles struct {
	Reference, Served, Baseline string
	// Introspection is the GraphQL snapshot Reference projects, or empty
	// for a product without one.
	Introspection string
	// Renames and Supersessions are the registers; either may be empty for
	// none.
	Renames, Supersessions string
	// Plan and Deviations hold the reasons a baseline may give, beside
	// Supersessions.
	Plan, Deviations string
	// Source is the repository's root, whose Go source says which
	// operations have a handler and which response fields a value. Empty,
	// the served document is taken at its word.
	Source  string
	Product Product
}

// ParityResult is a parity run: the report, the baseline it was checked
// against (empty when the file does not exist yet) and the diff.
type ParityResult struct {
	Report   *ParityReport
	Baseline *ParityBaseline
	Diff     ParityDiff
}

// Passed reports whether the run breaks no rule and the baseline accepts it
// exactly.
func (r *ParityResult) Passed() bool { return len(r.Report.Failures) == 0 && r.Diff.Clean() }

// ParityCheck compares the files f name.
func ParityCheck(f ParityFiles) (*ParityResult, error) {
	none := []byte("{}")
	var ref, introspection, served, renames, supersessions, plan, deviations []byte
	for _, in := range []struct {
		path   string
		absent []byte
		data   *[]byte
	}{
		{f.Reference, nil, &ref},
		{f.Introspection, []byte{}, &introspection},
		{f.Served, nil, &served},
		{f.Renames, none, &renames},
		{f.Supersessions, none, &supersessions},
		{f.Plan, nil, &plan},
		{f.Deviations, none, &deviations},
	} {
		if in.path == "" && in.absent != nil {
			*in.data = in.absent
			continue
		}
		data, err := os.ReadFile(in.path)
		if err != nil {
			return nil, fmt.Errorf("specref: %w", err)
		}
		*in.data = data
	}
	reg, err := ReadParityRegisters(renames, supersessions, f.Product.Name)
	if err != nil {
		return nil, err
	}
	reasons, err := ReadParityReasons(plan, deviations, supersessions)
	if err != nil {
		return nil, err
	}
	var usage *apiusage.Usage
	if f.Source != "" {
		if usage, err = apiusage.Read(os.DirFS(f.Source)); err != nil {
			return nil, fmt.Errorf("specref: %w", err)
		}
	}
	rep, err := f.Product.Parity(ParityInput{
		Reference: ref, Served: served, Introspection: introspection, Registers: reg, Usage: usage,
	})
	if err != nil {
		return nil, err
	}
	b := &ParityBaseline{}
	data, err := os.ReadFile(f.Baseline)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("specref: %w", err)
	default:
		if b, err = ReadParityBaseline(data); err != nil {
			return nil, err
		}
	}
	return &ParityResult{Report: rep, Baseline: b, Diff: rep.Diff(b, reasons)}, nil
}

// WriteParityBaseline rewrites the baseline file to list the current gaps,
// keeping the reasons it records for those still open, and returns the
// baseline it wrote.
func WriteParityBaseline(f ParityFiles) (*ParityBaseline, error) {
	res, err := ParityCheck(f)
	if err != nil {
		return nil, err
	}
	b := res.Report.Baseline(res.Baseline)
	files := map[string][]byte{filepath.Base(f.Baseline): b.JSON()}
	if err := writeFiles(filepath.Dir(f.Baseline), files); err != nil {
		return nil, fmt.Errorf("specref: %w", err)
	}
	return b, nil
}
