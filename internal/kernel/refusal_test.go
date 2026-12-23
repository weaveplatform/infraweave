package kernel_test

import (
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

func TestUnitARefusalIsTheCodeWithTheServicesOwnMessage(t *testing.T) {
	for _, c := range []struct{ code, message, want string }{
		{"AccessDenied", "User: x is not authorized to perform: sts:AssumeRole.", "AccessDenied: User: x is not authorized to perform: sts:AssumeRole"},
		{"AADSTS700213", "AADSTS700213: No matching record.", "AADSTS700213: No matching record"},
		{"AccessDenied", "", "AccessDenied"},
		{"AccessDenied", "AccessDenied", "AccessDenied"},
		{"", "two\nlines\tand\x00 a control", "two lines and a control"},
		{"", "", ""},
		{"invalid_grant", "bad token eyJhbGciOi.eyJzdWIi.c2ln", "invalid_grant: bad token [token]"},
		{"", strings.Repeat("é", 600), strings.Repeat("é", 250)},
	} {
		if got := kernel.Refusal(c.code, c.message); got != c.want {
			t.Errorf("Refusal(%q, %q) = %q, want %q", c.code, c.message, got, c.want)
		}
	}
}
