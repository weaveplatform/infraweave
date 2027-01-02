// Package kektest is the contract every KEK provider passes: Contract
// wraps and unwraps a data key, and checks that a wrapped key moved to
// another data key ID, or changed, fails to unwrap with kek.ErrUnwrap.
//
// # Input and output
//
// Contract calls the provider it is given and reports through testing.T.
// Replay reads the recorded exchanges of the file it is given, relative
// to the module root, through internal/platform/testkit/repofiles; Record writes them.
//
// # Dependencies
//
// It imports platform/crypt/kek and internal/platform/testkit/repofiles. Only the providers'
// tests import it.
package kektest
