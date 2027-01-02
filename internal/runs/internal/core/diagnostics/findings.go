package diagnostics

import (
	"fmt"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
)

// RequiredRuns is how many readings a 95th percentile needs.
const RequiredRuns = 3

// A duration is slow when it takes more than slowRatio times the 95th
// percentile and at least slowBy seconds longer.
const (
	slowRatio = 2
	slowBy    = 10
)

// Comparison is what a stack's runs measured in a window of days.
type Comparison struct {
	Days int
	// Runs is how many runs there are, and P95 the 95th percentile, in
	// seconds, of each duration at least RequiredRuns of them measured.
	Runs int
	P95  map[string]float64
}

// slow reports whether a duration of seconds stands out.
func (c Comparison) slow(name string, seconds float64) bool {
	p95, ok := c.P95[name]
	return ok && seconds > slowRatio*p95 && seconds-p95 >= slowBy
}

// The registries that serve the same providers under two addresses.
const (
	tofuRegistry      = "registry.opentofu.org/"
	terraformRegistry = "registry.terraform.io/"
)

// diagnose says how a run that ended in state went and what stands out in f.
// last are the figures of the stack's tracked run before it, nil for none,
// and private is whether it ran on a private worker pool.
func diagnose(state kernel.RunState, f Figures, c Comparison, last *Figures, private bool) read.Diagnosis {
	out := read.Diagnosis{Measured: true, Findings: []read.Finding{}}
	slow := c.slow(whole, f.Seconds)
	for _, s := range f.States {
		if !c.slow(stateKey(s.State), s.Seconds) {
			continue
		}
		slow = true
		out.Findings = append(out.Findings, read.Finding{
			Type: read.FindingSlowState, Severity: read.SeverityMajor,
			Title:          "Slow " + read.Phase(s.State),
			Description:    fmt.Sprintf("This state took %.0f seconds. 95%% of the stack's recent runs took at most %.0f.", s.Seconds, c.P95[stateKey(s.State)]),
			Recommendation: "Check the state's slowest resources and hooks.",
		})
	}
	versions := map[string][]string{}
	if last != nil {
		for _, p := range last.Providers {
			versions[p.Address] = p.Versions
		}
	}
	addresses := make([]string, len(f.Providers))
	for i, p := range f.Providers {
		addresses[i] = p.Address
	}
	for _, p := range f.Providers {
		if len(p.Versions) > 1 {
			out.Findings = append(out.Findings, read.Finding{
				Type: read.FindingProviderConflict, Severity: read.SeverityMajor,
				Title:          "One provider at several versions",
				Description:    fmt.Sprintf("The run installed %s at the versions %s.", p.Address, strings.Join(p.Versions, ", ")),
				Recommendation: "Commit the dependency lock file, so that every command installs one version.",
			})
		}
		if before := versions[p.Address]; len(before) > 0 && !same(before, p.Versions) {
			out.Findings = append(out.Findings, read.Finding{
				Type: read.FindingProviderChange, Severity: read.SeverityMinor,
				Title:          "Provider version changed",
				Description:    fmt.Sprintf("%s went from %s to %s since the stack's last tracked run.", p.Address, strings.Join(before, ", "), strings.Join(p.Versions, ", ")),
				Recommendation: "Commit the dependency lock file if you didn't mean to change the version.",
			})
		}
		if name, ok := strings.CutPrefix(p.Address, terraformRegistry); ok && slices.Contains(addresses, tofuRegistry+name) {
			out.Findings = append(out.Findings, read.Finding{
				Type: read.FindingProviderDuplicate, Severity: read.SeverityMinor,
				Title:          "One provider from two registries",
				Description:    fmt.Sprintf("The run installed %s from both registry.opentofu.org and registry.terraform.io.", name),
				Recommendation: "Name one source address for the provider in every module.",
			})
		}
		if private && f.Cached != nil && !*f.Cached && c.slow(providerKey(p.Address), p.Seconds) {
			out.Findings = append(out.Findings, read.Finding{
				Type:     read.FindingSlowInstall,
				Severity: read.SeverityMinor,
				Title:    "Slow provider install without a cache",
				Description: fmt.Sprintf(
					"Installing %s took %.0f seconds. 95%% of the stack's recent installs took at most %.0f.",
					p.Address,
					p.Seconds,
					c.P95[providerKey(p.Address)],
				),
				Recommendation: "Mount a provider cache in the pool's workers and set TF_PLUGIN_CACHE_DIR to it.",
			})
		}
	}
	switch {
	case state == kernel.RunStateFailed:
		out.Category = read.OutcomeFailed
	case state != kernel.RunStateFinished:
		out.Category = read.OutcomeInterrupted
	case slow:
		out.Category = read.OutcomeSlow
	case len(out.Findings) > 0:
		out.Category = read.OutcomeFinished
	default:
		out.Category = read.OutcomeHealthy
	}
	return out
}

func same(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}
