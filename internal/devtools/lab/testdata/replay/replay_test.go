package replay

import (
	"os"
	"testing"
)

// TestUnitReadsAFileAndSetsARunVariable reads input.txt, so Go's test cache
// keys it on that file, and sets GITHUB_REF, which reads its value first.
func TestUnitReadsAFileAndSetsARunVariable(t *testing.T) {
	t.Setenv("GITHUB_REF", "refs/heads/main")
	b, err := os.ReadFile("input.txt")
	if err != nil || Lines(b) != 1 {
		t.Fatalf("input.txt: %q, %v", b, err)
	}
}
