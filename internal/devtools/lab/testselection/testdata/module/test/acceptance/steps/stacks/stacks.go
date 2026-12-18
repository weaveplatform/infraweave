package stacks

import (
	"example.com/fixture/pkg/sdk"
	"example.com/fixture/test/acceptance/harness"
)

// Register adds the steps.
func Register() { sdk.Call(); harness.Run() }
