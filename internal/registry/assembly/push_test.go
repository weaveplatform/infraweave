package assembly

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// pushed is the full hash of the n-th pushed commit.
func pushed(n int) string { return fmt.Sprintf("%040x", 0xc0ffee00+n) }

// versions lists every version of the harness's module, failed ones too,
// as number@state.
func (h archiveHarness) versions(t *testing.T) []version.Version {
	t.Helper()
	vs, _, err := h.d.ver.Versions(t.Context(), h.acct, h.module, version.Page{IncludeFailed: true, Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	return vs
}

// holding releases number and leaves its version in state.
func (h archiveHarness) holding(t *testing.T, number string, state version.State) registryapi.Version {
	t.Helper()
	v := h.release(t, number)
	if state != version.StatePending {
		if _, err := h.d.store.SetVersionState(t.Context(), h.acct, h.module, v.ID, state); err != nil {
			t.Fatal(err)
		}
	}
	return v
}

// push hands the domain a push of commit to the module's tracked branch
// with outcome.
func (h archiveHarness) push(t *testing.T, commit string, outcome registryapi.PushOutcome) {
	t.Helper()
	if refused := h.refusal(t, commit, outcome); refused != "" {
		t.Fatalf("Pushed(%s, %s) refused %q, want nil", commit, outcome, refused)
	}
}

// refusal hands the domain a push as push does and answers the reason it
// refuses the push with, empty when it answers nil.
func (h archiveHarness) refusal(t *testing.T, commit string, outcome registryapi.PushOutcome) string {
	t.Helper()
	err := h.d.Modules().Pushed(t.Context(), registryapi.Push{
		Account: h.acct, Module: h.module, Branch: "main", Commit: commit, Outcome: outcome,
	})
	if refused, ok := errors.AsType[*registryapi.PushRefused](err); ok {
		return refused.Reason
	}
	if err != nil {
		t.Fatalf("Pushed(%s, %s) = %v, want nil or a refusal", commit, outcome, err)
	}
	return ""
}

// TestAccAPushReleasesTheNumberItsCommitNamesWhenNoLiveVersionHoldsIt
// checks that a tracking push releases the number its commit's file names,
// or 0.1.0 when it names none, whenever no PENDING or ACTIVE version holds
// it, silently creates nothing otherwise, and that every push to the
// tracked branch moves the module's tracked commit.
//
// ref: Spacelift as observed, 2026-12-19 and 2026-12-20; the maintainer's decision 8c of 2026-12-19
func TestAccAPushReleasesTheNumberItsCommitNamesWhenNoLiveVersionHoldsIt(t *testing.T) {
	for _, tc := range []struct {
		name   string
		file   string
		before func(t *testing.T, h archiveHarness)
		// want is the number the push releases, empty for none.
		want     string
		disabled bool
		// refused is the reason the tracking push is refused with, which
		// the commit reports; empty for none.
		refused string
	}{
		{
			name: "a free number", file: "module_version: 0.2.0\n", want: "0.2.0",
			before: func(t *testing.T, h archiveHarness) { h.holding(t, "0.1.0", version.StateActive) },
		},
		{
			name: "below the highest and skipping", file: "module_version: 0.4.0\n", want: "0.4.0",
			before: func(t *testing.T, h archiveHarness) {
				for _, n := range []string{"0.1.0", "0.2.0", "0.3.0", "1.0.0", "2.0.0"} {
					h.holding(t, n, version.StateActive)
				}
			},
		},
		{
			name: "held by an ACTIVE version", file: "module_version: 0.2.0\n",
			before: func(t *testing.T, h archiveHarness) { h.holding(t, "0.2.0", version.StateActive) },
		},
		{
			name: "held by a PENDING version", file: "module_version: 0.2.0\n",
			before: func(t *testing.T, h archiveHarness) { h.holding(t, "0.2.0", version.StatePending) },
		},
		{
			name: "a failed number", file: "module_version: 0.5.0\n", want: "0.5.0",
			before: func(t *testing.T, h archiveHarness) { h.holding(t, "0.5.0", version.StateFailed) },
		},
		{name: "no file", want: "0.1.0"},
		{
			name: "no number while the default is held", file: "tests: []\n",
			before: func(t *testing.T, h archiveHarness) { h.holding(t, "0.1.0", version.StateActive) },
		},
		{
			name: "no number after the default was deleted", file: "tests: []\n", want: "0.1.0",
			before: func(t *testing.T, h archiveHarness) {
				v := h.holding(t, "0.1.0", version.StateActive)
				if _, err := h.d.Modules().DeleteVersion(t.Context(), h.acct, h.module, v.ID); err != nil {
					t.Fatal(err)
				}
			},
		},
		{name: "a disabled module", file: "module_version: 0.2.0\n", disabled: true},
		{name: "a number that is no version", file: "module_version: banana\n", refused: "could not parse module version: invalid semantic version"},
		{name: "a file that is not YAML", file: "module_version: [0.2.0\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := fstest.MapFS{"main.tf": {Data: []byte("terraform {}\n")}}
			if tc.file != "" {
				files[".infraweave/config.yml"] = &fstest.MapFile{Data: []byte(tc.file)}
			}
			h := newArchiveHarness(t, "", files, DefaultSettings())
			if tc.before != nil {
				tc.before(t, h)
			}
			if tc.disabled {
				if _, err := h.d.svc.SetDisabled(t.Context(), kernel.Principal{AccountID: h.acct}, "terraform-aws-vpc", true); err != nil {
					t.Fatal(err)
				}
			}
			before := h.versions(t)
			for i, outcome := range []registryapi.PushOutcome{registryapi.PushIgnore, registryapi.PushPropose} {
				h.push(t, pushed(10+i), outcome)
				if got := h.versions(t); len(got) != len(before) {
					t.Errorf("a push answered %s created %d versions, want none", outcome, len(got)-len(before))
				}
			}
			if refused := h.refusal(t, pushed(1), registryapi.PushTrack); refused != tc.refused {
				t.Errorf("the tracking push was refused with %q, want %q", refused, tc.refused)
			}
			if tc.disabled {
				if _, err := h.d.svc.SetDisabled(t.Context(), kernel.Principal{AccountID: h.acct}, "terraform-aws-vpc", false); err != nil {
					t.Fatal(err)
				}
			}
			after := h.versions(t)
			created := []version.Version{}
			for _, v := range after {
				if !strings.Contains(fmt.Sprint(before), v.ID.String()) {
					created = append(created, v)
				}
			}
			for _, old := range before {
				for _, v := range after {
					if v.ID == old.ID && v.State != old.State {
						t.Errorf("version %s went from %s to %s", v.Number, old.State, v.State)
					}
				}
			}
			if tc.want == "" {
				if len(created) != 0 {
					t.Fatalf("the push created %v, want nothing", created)
				}
			} else {
				if len(created) != 1 {
					t.Fatalf("the push created %d versions, want %s", len(created), tc.want)
				}
				v := created[0]
				if v.Number.String() != tc.want || v.State != version.StatePending || v.Commit.Hash != pushed(1) || v.TriggeredBy != "" {
					t.Errorf("the push created %s %s at %s by %q, want %s PENDING at the pushed commit by nobody",
						v.Number, v.State, v.Commit.Hash, v.TriggeredBy, tc.want)
				}
				h.push(t, pushed(1), registryapi.PushTrack)
				if again := h.versions(t); len(again) != len(after) {
					t.Errorf("the same push delivered twice created %d more versions, want none", len(again)-len(after))
				}
			}
			if !tc.disabled {
				m, err := h.d.svc.Module(t.Context(), h.acct, "terraform-aws-vpc")
				if err != nil {
					t.Fatal(err)
				}
				if m.TrackedCommit == nil || *m.TrackedCommit != pushed(1) {
					t.Errorf("the module tracks %v, want the pushed commit %s", m.TrackedCommit, pushed(1))
				}
			}
		})
	}
}
