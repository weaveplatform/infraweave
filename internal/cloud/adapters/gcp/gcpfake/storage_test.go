package gcpfake_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/gcp/gcpfake"
)

// read gets the object at path, below /storage/v1/b/, with the bearer
// token, and answers the status and the content or the error's status.
func read(t *testing.T, x *fixture, path, bearer string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, x.url+"/storage/v1/b/"+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // a test's read
	body, _ := io.ReadAll(resp.Body)
	var refused struct {
		Error struct {
			Status string `json:"status"`
		} `json:"error"`
	}
	if resp.StatusCode != http.StatusOK && json.Unmarshal(body, &refused) == nil {
		return resp.StatusCode, refused.Error.Status
	}
	return resp.StatusCode, string(body)
}

// An object answers its content only to a bearer a member of its bucket
// names: the impersonated service account's access token, or a federated
// token whose mapped attribute a principalSet names; another service
// account's token, a federated token no member names, a token the fake
// never issued and an object it does not hold are refused as Cloud
// Storage refuses them, and every read is recorded with its reader.
func TestUnitAnObjectIsReadOnlyWithItsPrincipalsToken(t *testing.T) {
	x := setup(t, "")
	impersonated, err := x.credentials(t, x.token(nil)).Token()
	if err != nil {
		t.Fatal(err)
	}
	federated := func(caller string) string {
		t.Helper()
		answer := exchange(t, x, url.Values{
			"grant_type": {"urn:ietf:params:oauth:grant-type:token-exchange"}, "audience": {"//iam.googleapis.com/" + providerName},
			"subject_token_type": {"urn:ietf:params:oauth:token-type:jwt"}, "subject_token": {x.token(map[string]any{"callerId": caller})},
		})
		tok, _ := answer["access_token"].(string)
		if tok == "" {
			t.Fatalf("the exchange answered %v", answer)
		}
		return tok
	}
	direct, stranger := federated("infra"), federated("other")
	x.fake.AddObject("token-impersonated", "value", []byte("impersonated-value"), "serviceAccount:"+account)
	x.fake.AddObject("token-direct", "value", []byte("direct-value"), "principalSet:"+pool+"/attribute.caller/infra")
	for _, tc := range []struct {
		name, path, bearer string
		status             int
		want               string
	}{
		{"the service account's token", "token-impersonated/o/value?alt=media", impersonated.AccessToken, http.StatusOK, "impersonated-value"},
		{"the federated token the principalSet names", "token-direct/o/value?alt=media", direct, http.StatusOK, "direct-value"},
		{
			"the metadata without alt=media", "token-direct/o/value", direct, http.StatusOK,
			`{"bucket":"token-direct","kind":"storage#object","name":"value","size":"12"}` + "\n",
		},
		{
			"the federated token on the service account's bucket", "token-impersonated/o/value?alt=media", direct, http.StatusForbidden,
			"PERMISSION_DENIED",
		},
		{
			"the service account's token on the principalSet's bucket", "token-direct/o/value?alt=media", impersonated.AccessToken,
			http.StatusForbidden, "PERMISSION_DENIED",
		},
		{"a federated token no member names", "token-direct/o/value?alt=media", stranger, http.StatusForbidden, "PERMISSION_DENIED"},
		{"a token the fake never issued", "token-direct/o/value?alt=media", "ya29.forged", http.StatusUnauthorized, "UNAUTHENTICATED"},
		{"an object it does not hold", "token-direct/o/other?alt=media", direct, http.StatusNotFound, "NOT_FOUND"},
	} {
		if status, got := read(t, x, tc.path, tc.bearer); status != tc.status || got != tc.want {
			t.Errorf("%s: objects.get answered %d %q, want %d %q", tc.name, status, got, tc.status, tc.want)
		}
	}
	var reads []gcpfake.Call
	for _, c := range x.fake.Calls() {
		if c.Action == "objects.get" {
			reads = append(reads, c)
		}
	}
	if len(reads) != 8 || reads[0].ServiceAccount != account || reads[0].Status != http.StatusOK ||
		reads[1].Attributes["caller"] != "infra" || !reads[1].Verified || reads[1].Provider != providerName ||
		reads[5].Error == "" || reads[5].Status != http.StatusForbidden {
		t.Fatalf("the objects' reads = %+v", reads)
	}
}

// A grant made after the object exists lets its member read it, once,
// and tokeninfo refuses a token the fake never issued. Google Cloud names the
// service account of an access token only when the token carries the
// userinfo.email scope: a token with the storage scope alone is valid and
// answered without an email.
func TestUnitAGrantAtRunTimeLetsTheServiceAccountReadTheObject(t *testing.T) {
	x := setup(t, "")
	impersonated, err := x.credentials(t, x.token(nil)).Token()
	if err != nil {
		t.Fatal(err)
	}
	x.fake.AddObject("server", "value", []byte("server-value"))
	if status, got := read(t, x, "server/o/value?alt=media", impersonated.AccessToken); status != http.StatusForbidden {
		t.Fatalf("before the grant objects.get answered %d %q", status, got)
	}
	for range 2 {
		if !x.fake.GrantObject("server", "value", "serviceAccount:"+account) {
			t.Fatal("the fake granted no object it holds")
		}
	}
	if x.fake.GrantObject("server", "other", "serviceAccount:"+account) {
		t.Error("the fake granted an object it does not hold")
	}
	if status, got := read(t, x, "server/o/value?alt=media", impersonated.AccessToken); status != http.StatusOK || got != "server-value" {
		t.Fatalf("after the grant objects.get answered %d %q", status, got)
	}
	named, err := x.credentials(t, x.token(nil), "https://www.googleapis.com/auth/devstorage.read_only", gcpfake.EmailScope).Token()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, method, token string
		status              int
		want                string
	}{
		{"a form's token with the email scope", http.MethodPost, named.AccessToken, http.StatusOK, account},
		{"a query's token with the email scope", http.MethodGet, named.AccessToken, http.StatusOK, account},
		{"a token without the email scope", http.MethodPost, impersonated.AccessToken, http.StatusOK, ""},
		{"a token the fake never issued", http.MethodPost, "ya29.forged", http.StatusBadRequest, "invalid_token"},
	} {
		target, body := x.url+"/tokeninfo", url.Values{"access_token": {tc.token}}.Encode()
		if tc.method == http.MethodGet {
			target, body = target+"?"+body, ""
		}
		req, err := http.NewRequestWithContext(t.Context(), tc.method, target, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var info struct {
			Email string `json:"email"`
			Error string `json:"error"`
		}
		err = json.NewDecoder(resp.Body).Decode(&info)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != tc.status || info.Email+info.Error != tc.want {
			t.Errorf("%s: tokeninfo answered %d %+v, %v", tc.name, resp.StatusCode, info, err)
		}
	}
}
