package reader_test

import "testing"

// Twice is also a constant of the package under test.
const Twice = "../scripts"

func TestUnitExternal(t *testing.T) {
	t.Log(Twice)
}
