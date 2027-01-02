// Package stackstest is test support outside test/: its name ends in test,
// so the read ban covers it, and the time.Sleep ban does not.
package stackstest

import (
	"io/fs"
	"os"
	"time"
)

// Read breaks the read ban once with each reader it names.
func Read() ([]byte, *os.File, fs.FS) {
	b, _ := os.ReadFile("../../docs/guide.md")
	f, _ := os.Open("../../docs/guide.md")
	return b, f, os.DirFS("../../docs")
}

// Wait sleeps outside the time.Sleep ban.
func Wait() { time.Sleep(time.Millisecond) }
