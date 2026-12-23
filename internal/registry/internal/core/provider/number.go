package provider

import "regexp"

// number is a semantic version, MAJOR.MINOR.PATCH with an optional
// pre-release and without build metadata or a leading v, as semver.org
// spells its numeric and pre-release identifiers.
//
// ref: Spacelift's schema, "Semantically versioned number, unique for this provider."; C369
var number = regexp.MustCompile(`^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)` +
	`(-(0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*)(\.(0|[1-9]\d*|\d*[a-zA-Z-][0-9a-zA-Z-]*))*)?$`)

// ValidNumber reports whether n is a version number a provider version
// may take.
func ValidNumber(n string) bool { return number.MatchString(n) }
