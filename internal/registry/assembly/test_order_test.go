package assembly

import (
	"reflect"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// TestAccModuleTestCasesRunInDependencyOrder checks that a case that
// depends on others starts only once they passed, in the call that hears
// the last of them, and that once one of them failed each case that
// depends on it, directly or through another, gets a run created SKIPPED
// whose note names the run it depended on.
//
// ref: report 15 § 5.1, "in depends_on order when set"
// ref: Spacelift as observed, 2026-12-22 (C351): "run <id> from stack iwcmod, which this stack depends on, did not finish successfully or was skipped"
func TestAccModuleTestCasesRunInDependencyOrder(t *testing.T) {
	const chain = `module_version: 0.1.0
tests:
  - {name: a, id: a}
  - {name: b, id: b, depends_on: [a]}
  - {name: c, depends_on: [b]}
`
	t.Run("each waits for its dependency", func(t *testing.T) {
		h := newTestRunHarness(t, chain)
		v := h.released(t)
		if got := h.runs.titles(); !reflect.DeepEqual(got, []string{"a"}) {
			t.Fatalf("after the archive job the runs are %v, want a's alone", got)
		}
		h.end(t, h.runs.byTitle(t, "a"), kernel.RunStateFinished, "", true)
		if got := h.runs.titles(); !reflect.DeepEqual(got, []string{"a", "b"}) {
			t.Fatalf("after a passed the runs are %v, want a's and b's", got)
		}
		h.end(t, h.runs.byTitle(t, "b"), kernel.RunStateFinished, "", true)
		if got := h.runs.titles(); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
			t.Fatalf("after b passed the runs are %v, want a's, b's and c's", got)
		}
		if got := h.state(t, v.ID).State; got != version.StatePending {
			t.Errorf("before c ended the version is %s, want PENDING", got)
		}
		h.end(t, h.runs.byTitle(t, "c"), kernel.RunStateFinished, "", true)
		if got := h.state(t, v.ID).State; got != version.StateActive {
			t.Errorf("after c passed the version is %s, want ACTIVE", got)
		}
	})
	t.Run("a failed dependency", func(t *testing.T) {
		h := newTestRunHarness(t, chain)
		v := h.released(t)
		h.end(t, h.runs.byTitle(t, "a"), kernel.RunStateFailed, kernel.RunStateApplying, true)
		if got := h.state(t, v.ID).State; got != version.StateFailed {
			t.Errorf("after a failed the version is %s, want FAILED", got)
		}
		if got := h.runs.titles(); !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
			t.Fatalf("after a failed the runs are %v, want a's and b's and c's skipped", got)
		}
		a, b := h.runs.byTitle(t, "a"), h.runs.byTitle(t, "b")
		for i, upstream := range map[int]kernel.ULID{1: a, 2: b} {
			want := "run " + upstream.String() + " from module terraform-aws-vpc, which this module depends on, did not finish successfully or was skipped"
			if got := h.runs.got[i].SkipNote; got != want {
				t.Errorf("run %s is skipped with %q, want %q", h.runs.got[i].Title, got, want)
			}
		}
		if h.runs.got[0].SkipNote != "" {
			t.Errorf("run a is skipped with %q, want it run", h.runs.got[0].SkipNote)
		}
	})
}
