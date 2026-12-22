package version

import (
	"bytes"
	"testing"
)

// TestUnitVersionOrderFollowsPrecedence checks that Compare and the
// stored order both rank numbers by semantic-version precedence, through
// the example list of the Semantic Versioning specification.
//
// ref: https://semver.org/spec/v2.0.0.html § 11
func TestUnitVersionOrderFollowsPrecedence(t *testing.T) {
	t.Parallel()
	ranked := []string{
		"1.0.0-alpha", "1.0.0-alpha.1", "1.0.0-alpha.beta", "1.0.0-beta", "1.0.0-beta.2",
		"1.0.0-beta.11", "1.0.0-rc.1", "1.0.0", "1.0.1", "1.1.0", "2.0.0",
	}
	for i := range len(ranked) - 1 {
		lo, err := Parse(ranked[i])
		if err != nil {
			t.Fatal(err)
		}
		hi, err := Parse(ranked[i+1])
		if err != nil {
			t.Fatal(err)
		}
		if lo.Compare(hi) >= 0 || hi.Compare(lo) <= 0 {
			t.Errorf("Compare does not rank %s below %s", lo, hi)
		}
		if bytes.Compare(lo.Order(), hi.Order()) >= 0 {
			t.Errorf("the stored order does not rank %s below %s", lo, hi)
		}
		if same := lo; lo.Compare(same) != 0 {
			t.Errorf("%s does not equal itself", lo)
		}
	}
}
