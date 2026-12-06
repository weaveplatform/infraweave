package seal

import (
	"crypto/hmac"
	"testing"
)

func TestUnitSeal(t *testing.T) {
	a, b := Seal(nil), Seal(nil)
	if !hmac.Equal(a[:], b[:]) {
		t.Error("unequal")
	}
}
