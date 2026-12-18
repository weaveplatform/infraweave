package policies

import (
	"example.com/fixture/internal/store"
	"example.com/fixture/test/acceptance/harness"
)

// Register adds the steps.
func Register() { _ = store.Store(); harness.Run() }
