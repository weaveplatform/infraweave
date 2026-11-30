package http

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

func TestUnitSAMLSettingsNoPrincipal(t *testing.T) {
	ctx := context.Background()
	s := Server{}
	_, e1 := s.SamlSettings(ctx, api.SamlSettingsRequestObject{})
	_, e2 := s.SamlCreate(ctx, api.SamlCreateRequestObject{})
	_, e3 := s.SamlUpdate(ctx, api.SamlUpdateRequestObject{})
	_, e4 := s.SamlDelete(ctx, api.SamlDeleteRequestObject{})
	for i, err := range []error{e1, e2, e3, e4} {
		if pe, ok := errors.AsType[*problem.Error](err); !ok || pe.Problem.Status != http.StatusUnauthorized {
			t.Errorf("handler %d without a principal = %v", i, err)
		}
	}
}

// TestUnitSAMLSettingsView answers the metadata a SAML provider was given,
// the other kind null, and its admin login once it is enabled.
func TestUnitSAMLSettingsView(t *testing.T) {
	got := samlSettingsView(sso.Provider{Kind: sso.SAML, Settings: sso.Settings{
		IDPMetadata: "<EntityDescriptor/>", NameIDFormat: sso.NameIDPersistent,
	}})
	xml := "<EntityDescriptor/>"
	want := api.SAMLSettings{
		IdpMetadata: &xml, NameIDFormat: api.SAMLNameIDFormat("PERSISTENT"),
		ClaimMapping: api.ClaimMapping{Entries: []api.ClaimMappingEntry{}},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("static (-want +got):\n%s", diff)
	}
	got = samlSettingsView(sso.Provider{Kind: sso.SAML, AdminLogin: "ada", Settings: sso.Settings{
		IDPMetadataURL: "https://idp.example.com/metadata", NameIDFormat: sso.NameIDTransient,
		ClaimMapping: []sso.ClaimMappingEntry{{Name: "subject", Value: "uid"}},
	}})
	if got.IdpMetadata != nil || got.IdpMetadataURL == nil || *got.IdpMetadataURL != "https://idp.example.com/metadata" ||
		got.AdminLogin == nil || *got.AdminLogin != "ada" || len(got.ClaimMapping.Entries) != 1 {
		t.Errorf("dynamic = %+v", got)
	}
}
