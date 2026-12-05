// Package deps breaks test-deps by importing the suite it serves and the
// lab's suite definitions, which build on it.
package deps

import (
	_ "github.com/weaveplatform/infraweave/test/acceptance"
	_ "github.com/weaveplatform/infraweave/test/lab/suite"
)
