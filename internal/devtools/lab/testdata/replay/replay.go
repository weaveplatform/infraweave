// Package replay is a module whose test reads one file and one variable of
// the run, for the tests of infraweave-lab unit.
package replay

// Lines counts the lines of b.
func Lines(b []byte) int {
	n := 0
	for _, c := range b {
		if c == '\n' {
			n++
		}
	}
	return n
}
