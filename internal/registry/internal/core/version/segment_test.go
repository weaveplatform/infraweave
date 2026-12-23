package version_test

import (
	"testing"

	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// TestUnitVersionSegmentParse checks how the registry protocol reads a
// download's version segment: a leading v dropped and a missing patch read
// as 0, and a segment that is no version refused in Spacelift's words.
//
// ref: Spacelift as observed, 2026-12-19; report 15 § 9.3
func TestUnitVersionSegmentParse(t *testing.T) {
	t.Parallel()
	for segment, want := range map[string]string{"9.1": "9.1.0", "v9.1.0": "9.1.0", "9.1.0": "9.1.0"} {
		n, err := version.ParseSegment(segment)
		if err != nil || n.String() != want {
			t.Errorf("ParseSegment(%q) = %s, %v, want %s", segment, n, err, want)
		}
	}
	_, err := version.ParseSegment("abc")
	if err == nil || err.Error() != `invalid module version: "abc"` {
		t.Errorf(`ParseSegment("abc") = %v, want invalid module version: "abc"`, err)
	}
}
