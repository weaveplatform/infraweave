// Package deps breaks test-deps by importing the suite and manifest it serves.
package deps

import (
	_ "github.com/weaveplatform/infraweave/test/acceptance"
	_ "github.com/weaveplatform/infraweave/test/lab/deployment"
	_ "github.com/weaveplatform/infraweave/test/lab/suite"
)
