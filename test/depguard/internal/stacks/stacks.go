// Package stacks is production code, which the read ban leaves alone.
package stacks

import "os"

// Read reads p directly.
func Read(p string) []byte {
	b, _ := os.ReadFile(p)
	return b
}
