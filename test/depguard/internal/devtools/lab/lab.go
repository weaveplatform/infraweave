// Package lab breaks lab by importing the acceptance suite, which
// infraweave-lab reaches only through test/lab/suite.
package lab

import _ "github.com/weaveplatform/infraweave/test/acceptance"
