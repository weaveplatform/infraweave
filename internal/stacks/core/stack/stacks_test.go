package stack_test

import (
	"encoding/json"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/stacks/core/stack"
)

// TestUnitErrors checks that each refusal names what refused it.
func TestUnitErrors(t *testing.T) {
	for err, want := range map[error]string{
		&stack.SlugTaken{Slug: "infra"}:                         `stacks: slug "infra" is taken`,
		&stack.Denied{Action: accessapi.ActionStackUnlockForce}: "you may not perform STACK_UNLOCK_FORCE here",
		&stack.Locked{By: "alice"}:                              "the stack is locked by alice",
		&stack.SpaceError{Slug: "team"}:                         `stacks: no space "team"`,
	} {
		if got := err.Error(); got != want {
			t.Errorf("Error() = %q, want %q", got, want)
		}
	}
}

func TestUnitExternalAccess(t *testing.T) {
	for _, c := range []struct {
		vendor, config string
		want           bool
	}{
		{"terraform", `{"externalStateAccessEnabled": true}`, true},
		{"opentofu", `{"externalStateAccessEnabled": true}`, true},
		{"opentofu", `{}`, false},
		{"pulumi", `{"externalStateAccessEnabled": true}`, false},
	} {
		if got := stack.ExternalAccess(c.vendor, json.RawMessage(c.config)); got != c.want {
			t.Errorf("ExternalAccess(%s, %s) = %v", c.vendor, c.config, got)
		}
	}
}
