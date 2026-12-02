package leaf

import "testing"

func TestUnitName(t *testing.T) {
	if Name() == "" {
		t.Fatal("no name")
	}
}
