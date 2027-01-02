// Package acceptance breaks the bans outside a _test.go file: both cover
// every package under test/.
package acceptance

import (
	"os"
	"time"
)

// Wait breaks the time.Sleep ban.
func Wait() { time.Sleep(time.Millisecond) }

// Read breaks the read ban.
func Read(p string) ([]byte, error) { return os.ReadFile(p) }
