// Package layout holds the repository to the modular monolith. Graph is the
// declared graph, which says whose api each domain may import. The tests
// judge every import by it and by the rules of the shared trees, hold each
// domain to one shape, keep a domain's rules in its core (none in its root,
// and no transaction in an adapter), and hold the layout guide,
// docs/implementation/repo-layout.md, to the packages that exist.
//
// ref: decision 0004
//
// # Input and output
//
// Graph and Domains return copies of a table. The tests read the Go files of
// the repository and name each file that breaks a rule, and why.
//
// # Dependencies
//
// It imports the standard library alone; its tests read files through
// internal/platform/testkit/repofiles. internal/app's schema tests read
// Graph, and nothing else imports it.
package layout
