package version

import (
	"errors"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ref: Spacelift as observed, 2026-12-19: versionCreate's number forms,
// its order in the versions list and the numbers a held one refuses
func TestUnitVersionNumberRules(t *testing.T) {
	t.Parallel()
	t.Run("format", func(t *testing.T) {
		t.Parallel()
		for _, s := range []string{"0.1.0", "10.20.30"} {
			if _, err := Parse(s); err != nil {
				t.Errorf("Parse(%q) = %v, want a number", s, err)
			}
		}
		for _, s := range []string{"banana", "", "1.2.3.4", "1.x"} {
			_, err := Parse(s)
			if !errors.Is(err, ErrFormat) {
				t.Errorf("Parse(%q) = %v, want ErrFormat", s, err)
			}
		}
		if got := ErrFormat.Error(); got != "could not parse module version: invalid semantic version" {
			t.Errorf("ErrFormat = %q", got)
		}
		for _, s := range []string{"1.2.3+build", "1.2.3-rc.1+build.5"} {
			_, err := Parse(s)
			if !errors.Is(err, ErrBuildMetadata) {
				t.Errorf("Parse(%q) = %v, want ErrBuildMetadata", s, err)
			}
		}
		if got := ErrBuildMetadata.Error(); got != "infraweave does not support build metadata in module versions" {
			t.Errorf("ErrBuildMetadata = %q", got)
		}
	})
	t.Run("normalization", func(t *testing.T) {
		t.Parallel()
		for in, want := range map[string]string{
			"v0.1.1": "0.1.1", "0.2": "0.2.0", "01.2.3": "1.2.3", "1": "1.0.0", "v1": "1.0.0",
		} {
			n, err := Parse(in)
			if err != nil {
				t.Errorf("Parse(%q) = %v", in, err)
				continue
			}
			if got := n.String(); got != want {
				t.Errorf("Parse(%q).String() = %q, want %q", in, got, want)
			}
		}
	})
	t.Run("pre-release", func(t *testing.T) {
		t.Parallel()
		n, err := Parse("0.1.1-rc1")
		if err != nil {
			t.Fatalf("Parse(0.1.1-rc1) = %v", err)
		}
		if got := n.String(); got != "0.1.1-rc1" {
			t.Errorf("String() = %q, want 0.1.1-rc1", got)
		}
		want := []string{"2.0.0", "0.3.0", "0.2.0", "0.1.1", "0.1.1-rc1", "0.1.0", "0.0.9"}
		shuffled := []string{"0.1.0", "0.0.9", "2.0.0", "0.1.1-rc1", "0.2.0", "0.1.1", "0.3.0"}
		nums := make([]Number, 0, len(shuffled))
		for _, s := range shuffled {
			n, err := Parse(s)
			if err != nil {
				t.Fatalf("Parse(%q) = %v", s, err)
			}
			nums = append(nums, n)
		}
		slices.SortFunc(nums, func(a, b Number) int { return b.Compare(a) })
		got := make([]string, 0, len(nums))
		for _, n := range nums {
			got = append(got, n.String())
		}
		if !slices.Equal(got, want) {
			t.Errorf("highest first = %v, want %v", got, want)
		}
	})
	t.Run("reuse while held", func(t *testing.T) {
		t.Parallel()
		must := func(s string) Number {
			n, err := Parse(s)
			if err != nil {
				t.Fatalf("Parse(%q) = %v", s, err)
			}
			return n
		}
		id := kernel.NewULID()
		for _, state := range []State{StatePending, StateActive} {
			held := []Held{{ID: id, Number: must("0.2.0"), State: state, Commit: "c1c1c1c"}}
			err := Free(held, must("0.2.0"))
			inUse, ok := errors.AsType[*InUseError](err)
			if !ok {
				t.Fatalf("Free with 0.2.0 %s = %v, want *InUseError", state, err)
			}
			if inUse.Held.ID != id || inUse.Held.Commit != "c1c1c1c" {
				t.Errorf("in use by %+v, want ID %s and commit c1c1c1c", inUse.Held, id)
			}
		}
		failed := []Held{{ID: id, Number: must("0.2.0"), State: StateFailed, Commit: "c1c1c1c"}}
		if err := Free(failed, must("0.2.0")); err != nil {
			t.Errorf("Free with 0.2.0 FAILED = %v, want nil", err)
		}
		active := []Held{{ID: id, Number: must("0.1.0"), State: StateActive, Commit: "c1c1c1c"}}
		for _, s := range []string{"0.3.0", "2.0.0", "0.0.9"} {
			if err := Free(active, must(s)); err != nil {
				t.Errorf("Free(%s) with 0.1.0 ACTIVE = %v, want nil", s, err)
			}
		}
	})
}
