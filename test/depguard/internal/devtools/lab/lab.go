// Package lab breaks lab by importing the acceptance suite, which
// infraweave-lab reaches only through test/lab, and passes it with the
// deployment manifest of test/lab.
package lab

import (
	_ "github.com/weaveplatform/infraweave/test/acceptance"
	_ "github.com/weaveplatform/infraweave/test/lab/deployment"
)
