// Package specref breaks test-specs by importing an internal package: the
// reference generator imports neither the product nor the acceptance suite.
package specref

import _ "github.com/weaveplatform/infraweave/internal/kernel"
