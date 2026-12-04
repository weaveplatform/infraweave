// Package coverage joins cached package profiles and runtime coverage
// into the coverage baseline that pull requests publish.
//
// # Input and output
//
// It reads Go profiles and covdata directories and writes atomic text
// profiles for individual workloads and for the repository's gate.
//
// # Dependencies
//
// The Go tool converts runtime counter data to text profiles.
package coverage
