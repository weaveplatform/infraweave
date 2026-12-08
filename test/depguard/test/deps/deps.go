// Package deps breaks test-deps by importing the acceptance harness it serves
// and the capability profile definitions, which build on it.
package deps

import (
	_ "github.com/weaveplatform/infraweave/test/acceptance"
	_ "github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)
