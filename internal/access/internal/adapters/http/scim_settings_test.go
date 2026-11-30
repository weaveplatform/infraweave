package http

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/oauth"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/scim"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

func TestUnitSCIMSettingsNoPrincipal(t *testing.T) {
	ctx := context.Background()
	s := Server{}
	_, e1 := s.ScimSettings(ctx, api.ScimSettingsRequestObject{})
	_, e2 := s.CreateOauthClientForSCIM(ctx, api.CreateOauthClientForSCIMRequestObject{})
	_, e3 := s.ResetOauthClientForSCIM(ctx, api.ResetOauthClientForSCIMRequestObject{})
	_, e4 := s.DeleteOauthClientForSCIM(ctx, api.DeleteOauthClientForSCIMRequestObject{})
	for i, err := range []error{e1, e2, e3, e4} {
		if pe, ok := errors.AsType[*problem.Error](err); !ok || pe.Problem.Status != http.StatusUnauthorized {
			t.Errorf("handler %d without a principal = %v", i, err)
		}
	}
}

func TestUnitSCIMError(t *testing.T) {
	for err, status := range map[error]int{
		scim.ErrNoProvider:      http.StatusUnprocessableEntity,
		scim.ErrExists:          http.StatusConflict,
		port.ErrNotFound:        http.StatusNotFound,
		kernel.ErrUnavailable:   http.StatusServiceUnavailable,
		errors.New("unplanned"): http.StatusInternalServerError,
	} {
		got := scimError(err)
		pe, ok := errors.AsType[*problem.Error](got)
		if ok && pe.Problem.Status != status || !ok && status != http.StatusServiceUnavailable && status != http.StatusInternalServerError {
			t.Errorf("scimError(%v) = %v, want %d", err, got, status)
		}
	}
}

// TestUnitSCIMClientView answers the secret only when it is just made.
func TestUnitSCIMClientView(t *testing.T) {
	st := scim.Settings{
		Client: scim.Client{ID: kernel.NewULID()}, ConnectorBaseURL: "https://iw.example/scim/v2",
		AccessTokenEndpoint: "https://iw.example/oauth/token",
	}
	if v := scimClientView(st); v.ClientSecret != nil || v.ClientID != st.Client.ID.String() ||
		v.ConnnectorBaseURL != st.ConnectorBaseURL || v.AccessTokenEndpoint != st.AccessTokenEndpoint {
		t.Errorf("a read = %+v", v)
	}
	st.Secret = "s3cret"
	if v := scimClientView(st); v.ClientSecret == nil || *v.ClientSecret != "s3cret" {
		t.Errorf("a create = %+v", v)
	}
}

// TestUnitClientCredentials reads a client's credentials from Basic,
// form-encoded as RFC 6749 § 2.3.1 has it, or from the form, and refuses
// both at once and Basic credentials that are not form-encoded.
func TestUnitClientCredentials(t *testing.T) {
	req := func(form url.Values, user, pass string) *http.Request {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if user != "" {
			r.SetBasicAuth(user, pass)
		}
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		return r
	}
	id, secret, basic, err := clientCredentials(req(url.Values{}, "c%2B1", "s%3Ae"))
	if err != nil || id != "c+1" || secret != "s:e" || !basic {
		t.Errorf("Basic = %q %q %v, %v", id, secret, basic, err)
	}
	id, secret, basic, err = clientCredentials(req(url.Values{"client_id": {"c"}, "client_secret": {"s"}}, "", ""))
	if err != nil || id != "c" || secret != "s" || basic {
		t.Errorf("the form = %q %q %v, %v", id, secret, basic, err)
	}
	for name, r := range map[string]*http.Request{
		"both":           req(url.Values{"client_secret": {"s"}}, "c", "s"),
		"a bad encoding": req(url.Values{}, "c%zz", "s"),
	} {
		var e *oauth.Error
		if _, _, _, err := clientCredentials(r); !errors.As(err, &e) || e.Code != oauth.CodeInvalidRequest {
			t.Errorf("%s = %v", name, err)
		}
	}
}
