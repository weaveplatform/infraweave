package mid_test

import (
	"testing"

	"example.com/fixture/internal/fixturetest"
	"example.com/fixture/internal/mid"
)

func TestUnitMid(t *testing.T) { _ = mid.Mid() + fixturetest.Helper() }
