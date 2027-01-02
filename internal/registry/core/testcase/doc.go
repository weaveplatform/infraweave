// Package testcase reads what the registry needs of a module's
// .infraweave/config.yml: the number a release takes when its caller
// gives none, and the test cases each version is tested with; and it
// judges a test case from how its run ended.
//
// # Input and output
//
// ParseFile takes the file's bytes and answers a File, or an error
// wrapping ErrMalformed, a *VersionError or a *TestsError. Passed takes
// whether a case is negative and its run's runsapi.TestEnded and answers
// whether the case passed.
//
// # Dependencies
//
// It imports gopkg.in/yaml.v3, the kernel's run states, the runs
// domain's api for TestEnded and the stacks domain's api for the hook
// phases a case sets.
package testcase
