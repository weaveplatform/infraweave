// Package k8spin holds the k8s.io modules a dependency refresh must not move
// past the Kubernetes minor that the newest Helm release builds against.
// Helm's action package implements client-go interfaces, so a client-go
// minor newer than the one Helm's go.mod requires fails to compile with a
// missing-method error, and Helm releases lag Kubernetes by a minor.
//
// # Input and output
//
// Pins reads the repository's go.mod and Helm's go.mod and returns one
// module@vMAJOR.MINOR query for each k8s.io module the repository requires at
// a v0 release version, using the minor of k8s.io/client-go in Helm's go.mod.
// go get resolves such a query to the newest patch release of that minor.
// tools/k8spin prints the queries, one per line.
//
// # Dependencies
//
// golang.org/x/mod/modfile and golang.org/x/mod/semver, to parse the two
// go.mod files and read the minor.
package k8spin
