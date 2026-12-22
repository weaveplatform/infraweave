// Package testcase reads what the registry needs of a module's
// .infraweave/config.yml: the number a release takes when its caller
// gives none.
//
// # Input and output
//
// ParseFile takes the file's bytes and answers a File, or an error
// wrapping ErrMalformed, or a *VersionError.
//
// # Dependencies
//
// It imports gopkg.in/yaml.v3.
package testcase
