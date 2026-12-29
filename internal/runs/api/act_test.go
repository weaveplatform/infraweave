package api_test

import (
	"testing"

	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

func TestUnitARefusedActionSaysWhy(t *testing.T) {
	if got := (&runsapi.ActionRefused{Detail: "the stack is locked"}).Error(); got != "runs: the stack is locked" {
		t.Errorf("a refusal reads %q", got)
	}
}
