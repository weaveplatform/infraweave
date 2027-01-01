package diagnostics

import (
	"cmp"
	"maps"
	"slices"
	"strings"

	commonpb "go.opentelemetry.io/proto/otlp/common/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/traces"
)

const (
	// slowest is how many hooks and resources of a state, and how many
	// providers and modules of a run, are listed.
	slowest = 5
	// maxErrors and maxMessage bound what a failed state stores of its
	// errors, which its log holds in full.
	maxErrors  = 20
	maxMessage = 4096
)

// Figures are what one run's spans measured.
type Figures struct {
	// Seconds is the run's length: the sum of its states'.
	Seconds float64 `json:"seconds"`
	States  []State `json:"states"`
	// Providers are all the providers the run installed, longest first, as
	// a later run is compared with them.
	Providers []Provider `json:"providers,omitempty"`
	Modules   []Module   `json:"modules,omitempty"`
	// Cached is whether the run had a provider cache, nil when its worker
	// did not say.
	Cached *bool `json:"cached,omitempty"`
}

// State is what one state measured, over every time the run was in it.
type State struct {
	State   kernel.RunState `json:"state"`
	Seconds float64         `json:"seconds"`
	// Hooks and Resources are the slowest few, longest first.
	Hooks     []Hook     `json:"hooks,omitempty"`
	Resources []Resource `json:"resources,omitempty"`
	// Failed counts the resources that failed by type.
	Failed map[string]int `json:"failed,omitempty"`
	Errors []Error        `json:"errors,omitempty"`
}

// Hook is the time a state spent on one hook.
type Hook struct {
	Command string  `json:"command"`
	Phase   string  `json:"phase"`
	Seconds float64 `json:"seconds"`
}

// Resource is the time a state spent on one resource instance.
type Resource struct {
	Address string  `json:"address"`
	Type    string  `json:"type"`
	Seconds float64 `json:"seconds"`
	Failed  bool    `json:"failed,omitempty"`
}

// Error is what one span of a failed state said; Resource is empty for an
// error of no one resource.
type Error struct {
	Message  string `json:"message"`
	Resource string `json:"resource,omitempty"`
}

// Provider is the time a run spent installing one provider, and the versions
// it installed.
type Provider struct {
	Address  string   `json:"address"`
	Versions []string `json:"versions"`
	Seconds  float64  `json:"seconds"`
}

// Module is the time a run spent installing one module source.
type Module struct {
	Source  string  `json:"source"`
	Seconds float64 `json:"seconds"`
}

// Local reports whether the module is a directory of the run's own source.
func (m Module) Local() bool {
	return strings.HasPrefix(m.Source, "./") || strings.HasPrefix(m.Source, "../")
}

// The states a worker records spans of, in the order a run enters them.
var measured = []kernel.RunState{
	kernel.RunStateInitializing, kernel.RunStatePlanning, kernel.RunStateApplying, kernel.RunStateDestroying, kernel.RunStatePerforming,
}

// totals are the sums of spans by a key, in the order the keys came.
type totals[T any] struct {
	order []string
	by    map[string]*T
}

func (t *totals[T]) at(key string) *T {
	if t.by == nil {
		t.by = map[string]*T{}
	}
	if t.by[key] == nil {
		t.by[key], t.order = new(T), append(t.order, key)
	}
	return t.by[key]
}

// longest are the sums, longest first and at most n of them, all when n is 0.
func (t *totals[T]) longest(seconds func(T) float64, n int) []T {
	out := make([]T, len(t.order))
	for i, k := range t.order {
		out[i] = *t.by[k]
	}
	slices.SortStableFunc(out, func(a, b T) int { return cmp.Compare(seconds(b), seconds(a)) })
	if n > 0 && len(out) > n {
		out = out[:n]
	}
	return out
}

// sums are a state's spans as they are added up.
type sums struct {
	seconds   float64
	seen      bool
	failure   string
	hooks     totals[Hook]
	resources totals[Resource]
	errors    []Error
}

// Measure adds up spans, oldest first; false when no state is among them.
func Measure(spans []traces.Recorded) (Figures, bool) {
	var (
		out       Figures
		states    = map[kernel.RunState]*sums{}
		providers totals[Provider]
		modules   totals[Module]
		above     = make(map[string]*tracepb.Span, len(spans))
	)
	for _, s := range measured {
		states[s] = &sums{}
	}
	for _, r := range spans {
		above[string(r.Span.GetSpanId())] = r.Span
	}
	for _, r := range spans {
		in, sp, seconds := states[r.State], r.Span, traces.Lasted(r.Span).Seconds()
		if in == nil {
			continue
		}
		// A span inside one of the same thing is part of it.
		inner := func(key, value string) bool { return textOf(above[string(sp.GetParentSpanId())], key) == value }
		switch traces.TypeOf(sp) {
		case kernel.SpanTypeState:
			in.seconds, in.seen = in.seconds+seconds, true
			if failed(sp) {
				in.failure = sp.GetStatus().GetMessage()
			}
			if v := attribute(sp, kernel.ProviderCacheAttribute); v != nil {
				cached := v.GetBoolValue() || out.Cached != nil && *out.Cached
				out.Cached = &cached
			}
		case kernel.SpanTypeHook:
			phase, _, _ := strings.Cut(sp.GetName(), "_")
			command := textOf(sp, kernel.HookCommandAttribute)
			h := in.hooks.at(phase + " " + command)
			h.Command, h.Phase, h.Seconds = command, phase, h.Seconds+seconds
		case traces.TypeResource:
			address := textOf(sp, traces.ResourceAddress)
			if inner(traces.ResourceAddress, address) {
				continue
			}
			v := in.resources.at(address)
			v.Address, v.Type, v.Seconds = address, typeOf(address), v.Seconds+seconds
			if failed(sp) {
				v.Failed = true
				in.errors = append(in.errors, Error{Message: cut(sp.GetStatus().GetMessage()), Resource: address})
			}
		case traces.TypeProviderInstall:
			v := providers.at(textOf(sp, traces.ProviderAddress))
			v.Address, v.Seconds = textOf(sp, traces.ProviderAddress), v.Seconds+seconds
			if version := textOf(sp, traces.ProviderVersion); !slices.Contains(v.Versions, version) {
				v.Versions = append(v.Versions, version)
			}
		default:
			source := textOf(sp, traces.ModuleSource)
			if source == "" || inner(traces.ModuleSource, source) {
				continue
			}
			m := modules.at(source)
			m.Source, m.Seconds = source, m.Seconds+seconds
		}
	}
	for _, name := range measured {
		s := states[name]
		if !s.seen {
			continue
		}
		st := State{
			State: name, Seconds: s.seconds, Failed: map[string]int{},
			Hooks:     s.hooks.longest(func(h Hook) float64 { return h.Seconds }, slowest),
			Resources: s.resources.longest(func(r Resource) float64 { return r.Seconds }, slowest),
		}
		for _, r := range s.resources.by {
			if r.Failed {
				st.Failed[r.Type]++
			}
		}
		if len(s.errors) == 0 && s.failure != "" {
			s.errors = []Error{{Message: cut(s.failure)}}
		}
		st.Errors = s.errors[:min(len(s.errors), maxErrors)]
		out.Seconds, out.States = out.Seconds+s.seconds, append(out.States, st)
	}
	out.Providers = providers.longest(func(p Provider) float64 { return p.Seconds }, 0)
	out.Modules = modules.longest(func(m Module) float64 { return m.Seconds }, slowest)
	return out, len(out.States) > 0
}

func failed(s *tracepb.Span) bool {
	return s.GetStatus().GetCode() == tracepb.Status_STATUS_CODE_ERROR
}

func attribute(s *tracepb.Span, key string) *commonpb.AnyValue {
	for _, a := range s.GetAttributes() {
		if a.GetKey() == key {
			return a.GetValue()
		}
	}
	return nil
}

func textOf(s *tracepb.Span, key string) string { return attribute(s, key).GetStringValue() }

func cut(message string) string {
	if r := []rune(message); len(r) > maxMessage {
		return string(r[:maxMessage]) + "…"
	}
	return message
}

// typeOf is the resource type in a resource instance's address, such as
// aws_instance in module.web["a.b"].data.aws_instance.this[0].
func typeOf(address string) string {
	var (
		parts  []string
		part   strings.Builder
		quoted bool
		depth  int
		last   rune
	)
	for _, c := range address {
		switch {
		case c == '"' && last != '\\':
			quoted = !quoted
		case quoted:
		case c == '[':
			depth++
		case c == ']':
			depth--
		case depth > 0:
		case c == '.':
			parts = append(parts, part.String())
			part.Reset()
		default:
			part.WriteRune(c)
		}
		last = c
	}
	parts = append(parts, part.String())
	for len(parts) > 2 && parts[0] == "module" {
		parts = parts[2:]
	}
	if len(parts) > 2 {
		// A data source or an ephemeral resource.
		parts = parts[1:]
	}
	return parts[0]
}

// The names of a run's durations, as they are stored to be compared: the
// whole run, a state and a provider's install.
const whole = "run"

func stateKey(s kernel.RunState) string { return "state " + string(s) }
func providerKey(address string) string { return "provider " + address }

// Durations are f's durations by the names a comparison finds them by.
func (f Figures) Durations() map[string]float64 {
	out := map[string]float64{whole: f.Seconds}
	for _, s := range f.States {
		out[stateKey(s.State)] = s.Seconds
	}
	for _, p := range f.Providers {
		out[providerKey(p.Address)] = p.Seconds
	}
	return out
}

// AppliedKey is the name of the duration only a run that applied has.
var AppliedKey = stateKey(kernel.RunStateApplying)

// kinds are the types of the resources that failed in s, in order.
func (s State) kinds() []string { return slices.Sorted(maps.Keys(s.Failed)) }
