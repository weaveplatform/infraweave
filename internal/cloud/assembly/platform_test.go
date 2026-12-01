package assembly

import (
	"context"
	"errors"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/cloud/internal/azure"
)

// assertions answers a fixed assertion, or err.
type assertions struct {
	err   error
	asked []string
}

func (a *assertions) PlatformAssertion(_ context.Context, audience string) (accessapi.Token, error) {
	a.asked = append(a.asked, audience)
	return accessapi.Token{Raw: "assertion"}, a.err
}

func TestUnitPlatformSource(t *testing.T) {
	a := &assertions{}
	tok, err := platform{a}.Token(t.Context(), "api://AzureADTokenExchange")
	if err != nil || tok != "assertion" || len(a.asked) != 1 || a.asked[0] != "api://AzureADTokenExchange" {
		t.Fatalf("Token = %q, %v, asked %v", tok, err, a.asked)
	}
	a.err = errors.New("no key")
	if _, err := (platform{a}).Token(t.Context(), "a"); !errors.Is(err, a.err) {
		t.Fatalf("a failed signing = %v", err)
	}
	for _, id := range []string{azure.IdentityPlatform, azure.IdentityAWS} {
		s := Settings{Azure: azure.Settings{TenantID: "t", ClientID: "c", Identity: id}}
		if _, err := New(Deps{Settings: s, Assertions: a}); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
}
