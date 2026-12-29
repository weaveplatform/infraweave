package api

import "testing"

func TestUnitARefusedActionSaysWhy(t *testing.T) {
	if got := (&ActionRefused{Detail: "the stack is locked"}).Error(); got != "runs: the stack is locked" {
		t.Errorf("a refusal reads %q", got)
	}
}
