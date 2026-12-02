// Package suite breaks lab-suites by importing the acceptance suite and an
// internal package, neither of which the shared suite definitions may use.
package suite

import (
	_ "github.com/weaveplatform/infraweave/internal/kernel"
	_ "github.com/weaveplatform/infraweave/test/acceptance"
)
