package acceptance_test

import (
	"testing"

	"example.com/fixture/test/acceptance/harness"
	"example.com/fixture/test/acceptance/steps/policies"
	"example.com/fixture/test/acceptance/steps/stacks"
)

func TestAccFeatures(t *testing.T) { harness.Run(stacks.Register, policies.Register) }

func TestAccCaptures(t *testing.T) {}
