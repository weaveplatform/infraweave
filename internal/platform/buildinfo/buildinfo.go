package buildinfo

import "crypto/fips140"

var (
	version   = "devel"
	commit    = ""
	buildDate = ""
)

// Version returns the release version or "devel".
func Version() string { return version }

// Commit returns the source commit, if known.
func Commit() string { return commit }

// BuildDate returns the RFC 3339 build time, if known.
func BuildDate() string { return buildDate }

// Provenance returns the log attributes that name the build a process runs:
// its commit and its FIPS 140-3 mode (off, on or only) and Go Cryptographic
// Module version. A binary built without GOFIPS140 reports the module as
// "latest"; the attribute states what the binary reports and judges nothing.
func Provenance() []any {
	return []any{"commit", Commit(), "fips140", fipsMode(fips140.Enforced(), fips140.Enabled()), "fips140_module", fips140.Version()}
}

// fipsMode names the mode the runtime reports: only when it enforces the
// module, which implies on, else on when it enables it, else off.
func fipsMode(enforced, enabled bool) string {
	switch {
	case enforced:
		return "only"
	case enabled:
		return "on"
	}
	return "off"
}
