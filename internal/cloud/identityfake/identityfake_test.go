package identityfake_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/cloud/identityfake"
	"github.com/weaveplatform/infraweave/internal/cloud/internal/federationtest"
)

const (
	objectID = "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
	header   = "identity-header"
	uniqueID = "123456789012345678901"
)

func get(t *testing.T, u string, h map[string]string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, u, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range h {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // a test's read
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, b
}

func TestUnitIdentityTokensVerify(t *testing.T) {
	f := identityfake.New(objectID, header, uniqueID)
	srv := f.Start()
	t.Cleanup(srv.Close)
	v := federationtest.NewVerifier()
	v.SetClient(&http.Client{Timeout: 10 * time.Second})

	q := url.Values{"api-version": {"2019-08-01"}, "resource": {"api://AzureADTokenExchange"}}
	status, body := get(t, srv.URL+"/azure/msi/token?"+q.Encode(), map[string]string{"X-IDENTITY-HEADER": header})
	var answer struct {
		Token     string `json:"access_token"` //nolint:tagliatelle // the managed identity endpoint's spelling
		ExpiresOn string `json:"expires_on"`   //nolint:tagliatelle // as above
	}
	if status != http.StatusOK || json.Unmarshal(body, &answer) != nil || answer.ExpiresOn == "" {
		t.Fatalf("managed identity: %d %s", status, body)
	}
	claims, err := v.Verify(t.Context(), f.Issuer(identityfake.Azure), answer.Token)
	if err != nil || claims.String("sub") != objectID || claims.String("oid") != objectID ||
		!claims.Contains([]string{"api://AzureADTokenExchange"}) {
		t.Fatalf("managed identity token: %v %v", claims, err)
	}

	gq := url.Values{"audience": {"api://AzureADTokenExchange"}, "format": {"full"}}
	path := "/computeMetadata/v1/instance/service-accounts/default/identity?" + gq.Encode()
	status, body = get(t, srv.URL+path, map[string]string{"Metadata-Flavor": "Google"})
	if status != http.StatusOK {
		t.Fatalf("metadata: %d %s", status, body)
	}
	claims, err = v.Verify(t.Context(), f.Issuer(identityfake.Google), string(body))
	if err != nil || claims.String("sub") != uniqueID || f.Subject(identityfake.Google) != uniqueID {
		t.Fatalf("metadata token: %v %v", claims, err)
	}

	calls := f.Calls()
	if len(calls) != 2 || calls[0].Platform != identityfake.Azure || calls[0].Token != answer.Token ||
		calls[1].Platform != identityfake.Google || calls[1].Token != string(body) ||
		calls[1].Audience != "api://AzureADTokenExchange" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestUnitIdentityRefusals(t *testing.T) {
	f := identityfake.New(objectID, header, uniqueID)
	srv := f.Start()
	t.Cleanup(srv.Close)
	q := url.Values{"api-version": {"2019-08-01"}, "resource": {"api://AzureADTokenExchange"}}
	gq := url.Values{"audience": {"api://AzureADTokenExchange"}}
	metadata := "/computeMetadata/v1/instance/service-accounts/default/identity?"
	f.FailNext(identityfake.Azure, 1)
	f.FailNext(identityfake.Google, 1)
	for _, c := range []struct {
		name, path string
		header     map[string]string
		status     int
	}{
		{"no identity header", "/azure/msi/token?" + q.Encode(), nil, http.StatusUnauthorized},
		{"wrong identity header", "/azure/msi/token?" + q.Encode(), map[string]string{"X-IDENTITY-HEADER": "other"}, http.StatusUnauthorized},
		{"no resource", "/azure/msi/token?api-version=2019-08-01", map[string]string{"X-IDENTITY-HEADER": header}, http.StatusBadRequest},
		{"azure failing", "/azure/msi/token?" + q.Encode(), map[string]string{"X-IDENTITY-HEADER": header}, http.StatusInternalServerError},
		{"azure again", "/azure/msi/token?" + q.Encode(), map[string]string{"X-IDENTITY-HEADER": header}, http.StatusOK},
		{"no flavor", metadata + gq.Encode(), nil, http.StatusForbidden},
		{"no audience", metadata, map[string]string{"Metadata-Flavor": "Google"}, http.StatusBadRequest},
		{"google failing", metadata + gq.Encode(), map[string]string{"Metadata-Flavor": "Google"}, http.StatusInternalServerError},
		{"google again", metadata + gq.Encode(), map[string]string{"Metadata-Flavor": "Google"}, http.StatusOK},
	} {
		if status, body := get(t, srv.URL+c.path, c.header); status != c.status {
			t.Errorf("%s: %d %s, want %d", c.name, status, body, c.status)
		}
	}
	calls := f.Calls()
	if len(calls) != 9 {
		t.Fatalf("calls = %+v", calls)
	}
	for _, c := range calls {
		if (c.Status == http.StatusOK) != (c.Token != "") {
			t.Errorf("call %+v", c)
		}
	}
	f.FailNext(identityfake.Azure, 3)
	f.Reset()
	if status, _ := get(t, srv.URL+"/azure/msi/token?"+q.Encode(), map[string]string{"X-IDENTITY-HEADER": header}); status != http.StatusOK {
		t.Fatalf("after Reset: %d", status)
	}
	if calls := f.Calls(); len(calls) != 1 {
		t.Fatalf("after Reset: %+v", calls)
	}
	status, body := get(t, srv.URL+"/google/.well-known/openid-configuration", nil)
	if status != http.StatusOK || !strings.Contains(string(body), f.Issuer(identityfake.Google)+"/jwks") {
		t.Fatalf("discovery: %d %s", status, body)
	}
}
