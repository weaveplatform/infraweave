package features

import "github.com/weaveplatform/infraweave/internal/features/core/catalogue"

// IsCapability reports whether the catalogue has a capability name, which an
// operation's x-infraweave-feature names.
func IsCapability(name string) bool {
	f, ok := catalogue.Lookup(name)
	return ok && f.Kind == catalogue.Capability
}

// IsOption reports whether the catalogue has an option name, which a
// property's x-infraweave-feature names.
func IsOption(name string) bool {
	f, ok := catalogue.Lookup(name)
	return ok && f.Kind == catalogue.Option
}

// IsOperator reports whether name is the capability that the operator API's
// every operation names.
func IsOperator(name string) bool { return name == catalogue.Operator }
