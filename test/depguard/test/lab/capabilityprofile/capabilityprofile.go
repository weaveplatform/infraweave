// Package capabilityprofile breaks lab-suites by importing the acceptance
// harness and an internal package, neither of which the shared capability
// profile definitions may use.
package capabilityprofile

import (
	_ "github.com/weaveplatform/infraweave/internal/kernel"
	_ "github.com/weaveplatform/infraweave/test/acceptance"
)
