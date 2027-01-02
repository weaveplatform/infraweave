package entrafake_test

import (
	"io"
	"net/http"
	"net/url"
	"testing"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure/entrafake"
)

// secretToken is the access token Entra ID issues the client id with secret for
// scope.
func (f *fixture) secretToken(t *testing.T, id, secret, scope string) string {
	t.Helper()
	status, out := f.do(t, http.MethodPost, "/"+tenant+"/oauth2/v2.0/token", "", url.Values{
		"grant_type": {"client_credentials"}, "client_id": {id}, "client_secret": {secret}, "scope": {scope},
	}.Encode())
	tok, _ := out["access_token"].(string)
	if status != http.StatusOK || tok == "" {
		t.Fatalf("the token of %s answered %d %v", id, status, out)
	}
	return tok
}

// getBlob reads the blob at path with the bearer token, sending
// x-ms-version when version holds one, and answers the status and the
// content or the x-ms-error-code.
func (f *fixture) getBlob(t *testing.T, path, token, version string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, f.srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if version != "" {
		req.Header.Set("x-ms-version", version)
	}
	resp, err := f.http.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // a test's read
	body, _ := io.ReadAll(resp.Body)
	if code := resp.Header.Get("x-ms-error-code"); code != "" {
		return resp.StatusCode, code
	}
	return resp.StatusCode, string(body)
}

// A blob answers its content only to a storage token of a client that
// reads its container; another client's storage token, the reader's
// token for another scope, no token, a token Entra never issued, a blob
// it does not hold and a request without x-ms-version are refused as
// Azure Storage refuses them, and every read is recorded with its client.
func TestUnitABlobIsReadOnlyWithItsClientsStorageToken(t *testing.T) {
	f := start(t)
	reader, other := "aaaaaaaa-0000-0000-0000-000000000001", "aaaaaaaa-0000-0000-0000-000000000002"
	f.fake.AddSecret(tenant, reader, "reader-secret")
	f.fake.AddSecret(tenant, other, "other-secret")
	f.fake.AddBlob("token", "value", []byte("the-value"), reader)
	storage := f.secretToken(t, reader, "reader-secret", entrafake.StorageScope)
	management := f.secretToken(t, reader, "reader-secret", "https://management.azure.com/.default")
	stranger := f.secretToken(t, other, "other-secret", entrafake.StorageScope)
	const version = "2021-08-06"
	for _, tc := range []struct {
		name, path, token, version string
		status                     int
		want                       string
	}{
		{"the reader's storage token", "/blob/token/value", storage, version, http.StatusOK, "the-value"},
		{"another client's storage token", "/blob/token/value", stranger, version, http.StatusForbidden, "AuthorizationPermissionMismatch"},
		{"the reader's management token", "/blob/token/value", management, version, http.StatusUnauthorized, "InvalidAuthenticationInfo"},
		{
			"a token Entra never issued", "/blob/token/value", "eyJ0eXAiOiJKV1QifQ.forged", version, http.StatusUnauthorized,
			"InvalidAuthenticationInfo",
		},
		{"no token", "/blob/token/value", "", version, http.StatusUnauthorized, "NoAuthenticationInformation"},
		{"a blob it does not hold", "/blob/other/value", storage, version, http.StatusNotFound, "BlobNotFound"},
		{"no x-ms-version", "/blob/token/value", storage, "", http.StatusBadRequest, "MissingRequiredHeader"},
	} {
		if status, got := f.getBlob(t, tc.path, tc.token, tc.version); status != tc.status || got != tc.want {
			t.Errorf("%s: Get Blob answered %d %q, want %d %q", tc.name, status, got, tc.status, tc.want)
		}
	}
	var reads []entrafake.Call
	for _, c := range f.fake.Calls() {
		if c.Method == http.MethodGet && c.Path == "/blob/token/value" {
			reads = append(reads, c)
		}
	}
	if len(reads) != 6 || reads[0].Client != reader || reads[0].Scope != entrafake.StorageScope || reads[0].Status != http.StatusOK ||
		reads[1].Client != other || reads[1].Error != "AuthorizationPermissionMismatch" {
		t.Fatalf("the blob's reads = %+v", reads)
	}
}

// A grant made after the blob exists lets its client read it, and the
// fake refuses to grant a blob it does not hold.
func TestUnitAGrantAtRunTimeLetsTheApplicationReadTheBlob(t *testing.T) {
	f := start(t)
	app := "aaaaaaaa-0000-0000-0000-000000000003"
	f.fake.AddSecret(tenant, app, "app-secret")
	f.fake.AddBlob("server", "value", []byte("server-value"))
	storage := f.secretToken(t, app, "app-secret", entrafake.StorageScope)
	if status, got := f.getBlob(t, "/blob/server/value", storage, "2021-08-06"); status != http.StatusForbidden {
		t.Fatalf("before the grant Get Blob answered %d %q", status, got)
	}
	for range 2 {
		if !f.fake.GrantBlob("server", "value", app) {
			t.Fatal("the fake granted no blob it holds")
		}
	}
	if f.fake.GrantBlob("server", "other", app) {
		t.Error("the fake granted a blob it does not hold")
	}
	if status, got := f.getBlob(t, "/blob/server/value", storage, "2021-08-06"); status != http.StatusOK || got != "server-value" {
		t.Fatalf("after the grant Get Blob answered %d %q", status, got)
	}
}
