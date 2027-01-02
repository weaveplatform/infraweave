package hostidentity_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
)

const uniqueID = "104857600000000000001"

// host serves the metadata server and points the metadata client at it.
func host(t *testing.T) *identityfake.Fake {
	t.Helper()
	f := identityfake.New("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "header", uniqueID)
	srv := f.Start()
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GCE_METADATA_HOST", u.Host)
	return f
}

// claims are the sub and aud of a compact JWT, read without verifying it.
func claims(t *testing.T, tok string) (sub, aud string) {
	t.Helper()
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("%d parts", len(parts))
	}
	b, err := base64.RawURLEncoding.DecodeString(parts[1])
	var c struct {
		Sub string `json:"sub"`
		Aud string `json:"aud"`
	}
	if err != nil || json.Unmarshal(b, &c) != nil {
		t.Fatalf("the payload: %v", err)
	}
	return c.Sub, c.Aud
}

func TestUnitAudiences(t *testing.T) {
	f := host(t)
	src := hostidentity.NewMetadata(nil)
	b, err := hostidentity.Retriever{Src: src, Audience: hostidentity.STSAudience}.GetIdentityToken()
	if err != nil {
		t.Fatal(err)
	}
	if sub, aud := claims(t, string(b)); sub != uniqueID || aud != hostidentity.STSAudience {
		t.Fatalf("AWS's token names %s for %s", sub, aud)
	}
	tok, err := hostidentity.Assertion(src, hostidentity.EntraAudience)(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if sub, aud := claims(t, tok); sub != uniqueID || aud != hostidentity.EntraAudience {
		t.Fatalf("Entra's token names %s for %s", sub, aud)
	}
	calls := f.Calls()
	if len(calls) != 2 || calls[0].Audience != hostidentity.STSAudience || calls[1].Audience != hostidentity.EntraAudience {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestUnitMetadataFails(t *testing.T) {
	f := host(t)
	f.FailNext(identityfake.GCP, 1<<20)
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	_, err := hostidentity.NewMetadata(&http.Client{}).Token(ctx, hostidentity.STSAudience)
	if err == nil || !strings.HasPrefix(err.Error(), "the Google Cloud metadata server: ") {
		t.Fatalf("Token = %v", err)
	}
	if _, err := (hostidentity.Retriever{Src: stub{}, Audience: "a"}).GetIdentityToken(); !errors.Is(err, errStub) {
		t.Fatalf("GetIdentityToken = %v", err)
	}
}

func TestUnitMetadataEmpty(t *testing.T) {
	r := chi.NewRouter()
	r.Get("/computeMetadata/v1/instance/service-accounts/default/identity", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Metadata-Flavor", "Google")
		_, _ = w.Write([]byte(" \n"))
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	t.Setenv("GCE_METADATA_HOST", strings.TrimPrefix(srv.URL, "http://"))
	if _, err := hostidentity.NewMetadata(nil).Token(t.Context(), hostidentity.STSAudience); !errors.Is(err, hostidentity.ErrEmpty) {
		t.Fatalf("Token = %v", err)
	}
}

var errStub = errors.New("stub")

type stub struct{}

func (stub) Token(context.Context, string) (string, error) { return "", errStub }
