package stacks

import (
	"os"
	"testing"
	"time"
)

// TestWait breaks the time.Sleep ban.
func TestWait(t *testing.T) {
	time.Sleep(time.Millisecond)
}

// TestRead breaks the read ban once with each reader it names.
func TestRead(t *testing.T) {
	_, _ = os.ReadFile("../../docs/guide.md")
	f, _ := os.Open("../../docs/guide.md")
	_ = f
	_ = os.DirFS("../../docs")
}
