// Package leaf imports core and is imported by nothing.
package leaf

import "example.test/fixture/core"

// Name is core's.
func Name() string { return core.Name }
