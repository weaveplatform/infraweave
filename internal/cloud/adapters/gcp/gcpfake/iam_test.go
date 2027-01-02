package gcpfake_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/federationtest"
	"github.com/weaveplatform/infraweave/internal/cloud/adapters/gcp/gcpfake"
)

const (
	project      = "infraweave-installation"
	installation = "ya29.metadata-installation" //nolint:gosec // a test's token
	stackAccount = "iw-01jc0000000000000000000000@" + project + ".iam.gserviceaccount.com"
)

// iam serves a fake whose installation is project, acting with the
// fixed token installation or as the service account named account.
func iam(t *testing.T, account string) (*gcpfake.Fake, string) {
	t.Helper()
	f := gcpfake.New(gcpfake.Options{Project: project, Account: account, Token: installation})
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv.URL
}

// call sends method to path with body as bearer, answering the status and
// the decoded body.
func call(t *testing.T, method, url, bearer, body string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close() //nolint:errcheck // a test's read
	b, _ := io.ReadAll(resp.Body)
	out := map[string]any{}
	_ = json.Unmarshal(b, &out)
	return resp.StatusCode, out
}

const createBody = `{"accountId":"iw-01jc0000000000000000000000","serviceAccount":{"displayName":"infra","description":"infraweave-acme-01JC0000000000000000000000"}}`

func TestUnitIAMCreatesGetsAndDeletesTheInstallationsAccounts(t *testing.T) {
	f, url := iam(t, "")
	base := url + "/v1/projects/" + project + "/serviceAccounts"
	status, out := call(t, http.MethodPost, base, installation, createBody)
	if status != http.StatusOK || out["email"] != stackAccount || out["displayName"] != "infra" ||
		len(out["uniqueId"].(string)) != 21 {
		t.Fatalf("create = %d %v", status, out)
	}
	if status, out := call(t, http.MethodPost, base, installation, createBody); status != http.StatusConflict ||
		out["error"].(map[string]any)["status"] != "ALREADY_EXISTS" {
		t.Fatalf("a second create = %d %v", status, out)
	}
	if status, got := call(t, http.MethodGet, base+"/"+stackAccount, installation, ""); status != http.StatusOK ||
		got["uniqueId"] != out["uniqueId"] {
		t.Fatalf("get = %d %v", status, got)
	}
	if got := f.Created(); len(got) != 1 || got[0].Description != "infraweave-acme-01JC0000000000000000000000" {
		t.Fatalf("created = %+v", got)
	}
	tok := url + "/v1/projects/-/serviceAccounts/" + stackAccount + ":generateAccessToken"
	status, issued := call(t, http.MethodPost, tok, installation,
		`{"scope":["https://www.googleapis.com/auth/compute"],"lifetime":"3600s"}`)
	if status != http.StatusOK || !strings.HasPrefix(issued["accessToken"].(string), "ya29.sa-") {
		t.Fatalf("generateAccessToken = %d %v", status, issued)
	}
	calls := f.Calls()
	last := calls[len(calls)-1]
	if last.Token != issued["accessToken"] || last.Lifetime != "3600s" ||
		!slices.Equal(last.Scopes, []string{"https://www.googleapis.com/auth/compute"}) {
		t.Fatalf("call = %+v", last)
	}
	if status, _ := call(t, http.MethodDelete, base+"/"+stackAccount, installation, ""); status != http.StatusOK {
		t.Fatalf("delete = %d", status)
	}
	for _, m := range []string{http.MethodDelete, http.MethodGet} {
		if status, _ := call(t, m, base+"/"+stackAccount, installation, ""); status != http.StatusNotFound {
			t.Fatalf("%s of a deleted account = %d", m, status)
		}
	}
	if status, _ := call(t, http.MethodPost, tok, installation, `{}`); status != http.StatusUnauthorized {
		t.Fatalf("a token of a deleted account = %d", status)
	}
	if len(f.Created()) != 0 {
		t.Fatal("the account outlived its delete")
	}
}

func TestUnitIAMRefusesAnotherCallerProjectOrAccountID(t *testing.T) {
	_, url := iam(t, "")
	for _, c := range []struct {
		name, path, bearer, body string
		want                     int
	}{
		{"no bearer", "/v1/projects/" + project + "/serviceAccounts", "", createBody, http.StatusUnauthorized},
		{"another bearer", "/v1/projects/" + project + "/serviceAccounts", "ya29.other", createBody, http.StatusUnauthorized},
		{"another project", "/v1/projects/other/serviceAccounts", installation, createBody, http.StatusForbidden},
		{"a short ID", "/v1/projects/" + project + "/serviceAccounts", installation, `{"accountId":"iw"}`, http.StatusBadRequest},
		{"not JSON", "/v1/projects/" + project + "/serviceAccounts", installation, `{`, http.StatusBadRequest},
		{"another method", "/v1/projects/-/serviceAccounts/" + stackAccount + ":signJwt", installation, `{}`, http.StatusNotFound},
	} {
		if status, _ := call(t, http.MethodPost, url+c.path, c.bearer, c.body); status != c.want {
			t.Errorf("%s: %d, want %d", c.name, status, c.want)
		}
	}
}

func TestUnitIAMFaults(t *testing.T) {
	f, url := iam(t, "")
	base := url + "/v1/projects/" + project + "/serviceAccounts"
	for fault, want := range map[gcpfake.Fault]int{
		gcpfake.FaultDenied: http.StatusForbidden, gcpfake.FaultNotFound: http.StatusNotFound,
	} {
		f.FailNext(fault, 1)
		if status, _ := call(t, http.MethodPost, base, installation, createBody); status != want {
			t.Errorf("fault %d: %d", fault, status)
		}
	}
	for _, m := range []string{http.MethodGet, http.MethodDelete} {
		f.FailNext(gcpfake.FaultServerError, 1)
		if status, _ := call(t, m, base+"/"+stackAccount, installation, ""); status != http.StatusInternalServerError {
			t.Errorf("%s: %d", m, status)
		}
	}
	for _, c := range f.Calls() {
		if c.Project != project || c.Status/100 == 2 {
			t.Fatalf("call = %+v", c)
		}
	}
}

// An installation that federates impersonates its own account, whose
// tokens then act as the installation.
func TestUnitIAMTakesTheInstallationAccountsImpersonatedTokens(t *testing.T) {
	const own = "infraweave@" + project + ".iam.gserviceaccount.com"
	is := federationtest.NewIssuer()
	t.Cleanup(is.Close)
	f, url := iam(t, own)
	f.SetIssuerClient(&http.Client{Timeout: 10 * time.Second})
	if err := f.AddProvider(gcpfake.Provider{
		Name: providerName, AttributeMapping: map[string]string{"google.subject": "assertion.sub"},
		OIDC: gcpfake.OIDC{IssuerURI: is.URL, AllowedAudiences: []string{"aws"}},
	}); err != nil {
		t.Fatal(err)
	}
	f.AddServiceAccount(own, gcpfake.Policy{Bindings: []gcpfake.Binding{
		{Role: "roles/iam.workloadIdentityUser", Members: []string{"principal:" + pool + "/subject/server"}},
	}})
	x := &fixture{fake: f, issuer: is, url: url}
	sts := exchange(t, x, map[string][]string{
		"grant_type": {"urn:ietf:params:oauth:grant-type:token-exchange"}, "audience": {"//iam.googleapis.com/" + providerName},
		"subject_token_type": {"urn:ietf:params:oauth:token-type:jwt"},
		"subject_token":      {is.Sign(is.Token(map[string]any{"sub": "server", "aud": "aws"}))},
	})
	federated, _ := sts["access_token"].(string)
	base := url + "/v1/projects/" + project + "/serviceAccounts"
	if status, _ := call(t, http.MethodPost, base, federated, createBody); status != http.StatusUnauthorized {
		t.Fatalf("the federated token itself created an account: %d", status)
	}
	status, out := call(t, http.MethodPost, url+"/v1/projects/-/serviceAccounts/"+own+":generateAccessToken", federated, `{}`)
	if status != http.StatusOK {
		t.Fatalf("impersonate = %d %v", status, out)
	}
	if status, _ := call(t, http.MethodPost, base, out["accessToken"].(string), createBody); status != http.StatusOK {
		t.Fatalf("create as the installation's account = %d", status)
	}
}

// IAM answers an account it created and has not replicated as unknown.
func TestUnitDelayReadsHidesANewAccountFromItsFirstReads(t *testing.T) {
	f, base := iam(t, "")
	send := func(method, path, body string) int {
		t.Helper()
		req, err := http.NewRequestWithContext(t.Context(), method, base+"/v1/projects/"+project+"/serviceAccounts"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+installation)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close() //nolint:errcheck // nothing is read
		return resp.StatusCode
	}
	f.DelayReads(2)
	if got := send(http.MethodPost, "", `{"accountId":"iw-01jc0000000000000000000000"}`); got != http.StatusOK {
		t.Fatalf("create = %d", got)
	}
	for n, want := range []int{http.StatusNotFound, http.StatusNotFound, http.StatusOK} {
		if got := send(http.MethodGet, "/"+stackAccount, ""); got != want {
			t.Fatalf("read %d = %d, want %d", n+1, got, want)
		}
	}
}
