package entrafake_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// customer is a tenant whose admin may consent to an application.
const customer = "99999999-8888-7777-6666-555555555555"

// operator signs in as the operator's client and creates an application,
// answering the operator's token and the application's object and client
// IDs.
func (f *fixture) operator(t *testing.T) (token, id, appID string) {
	t.Helper()
	f.fake.AddSecret(tenant, "operator", "secret")
	status, out := f.token(t, url.Values{
		"grant_type": {"client_credentials"}, "client_id": {"operator"}, "client_secret": {"secret"},
	})
	if status != http.StatusOK {
		t.Fatalf("token: %d %v", status, out)
	}
	token, _ = out["access_token"].(string)
	status, app := f.do(t, http.MethodPost, "/v1.0/applications", token,
		`{"displayName":"infraweave-acme-01","signInAudience":"AzureADMultipleOrgs"}`)
	if status != http.StatusCreated {
		t.Fatalf("create: %d %v", status, app)
	}
	id, _ = app["id"].(string)
	appID, _ = app["appId"].(string)
	return token, id, appID
}

// signIn asks the customer's tenant for a token of appID with secret.
func (f *fixture) signIn(t *testing.T, appID, secret string) (int, map[string]any) {
	t.Helper()
	return f.do(t, http.MethodPost, "/"+customer+"/oauth2/v2.0/token", "", url.Values{
		"grant_type": {"client_credentials"}, "client_id": {appID}, "client_secret": {secret},
		"scope": {"https://management.azure.com/.default"},
	}.Encode())
}

func TestUnitPasswords(t *testing.T) {
	f := start(t)
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	f.fake.SetClock(func() time.Time { return now })
	token, id, appID := f.operator(t)
	path := "/v1.0/applications/" + id
	end := now.Add(48 * time.Hour).Format(time.RFC3339)
	status, pw := f.do(t, http.MethodPost, path+"/addPassword", token,
		`{"passwordCredential":{"displayName":"infraweave","endDateTime":"`+end+`"}}`)
	key, _ := pw["keyId"].(string)
	secret, _ := pw["secretText"].(string)
	if status != http.StatusOK || key == "" || secret == "" || f.fake.Secret(key) != secret {
		t.Fatalf("addPassword: %d %v", status, pw)
	}
	if got := f.fake.Passwords(id); len(got) != 1 || got[0].KeyID != key || got[0].DisplayName != "infraweave" {
		t.Fatalf("passwords %+v", got)
	}
	if status, app := f.do(t, http.MethodGet, path, token, ""); status != http.StatusOK ||
		strings.Contains(asJSON(app), secret) || !strings.Contains(asJSON(app), key) {
		t.Fatalf("the application lists its password's value or not its key: %v", app)
	}
	// Without consent the customer's tenant does not know the application.
	if status, out := f.signIn(t, appID, secret); status != http.StatusBadRequest ||
		!strings.Contains(out["error_description"].(string), "AADSTS700016") {
		t.Fatalf("no consent: %d %v", status, out)
	}
	sp := f.fake.Consent(customer, appID)
	if again := f.fake.Consent(customer, appID); again != sp || sp == "" {
		t.Fatalf("consent again: %q, %q", sp, again)
	}
	status, out := f.signIn(t, appID, secret)
	if status != http.StatusOK {
		t.Fatalf("sign in: %d %v", status, out)
	}
	tok, _ := out["access_token"].(string)
	calls := f.fake.Calls()
	if last := calls[len(calls)-1]; last.Credential != key || last.Client != appID || last.Tenant != customer {
		t.Fatalf("call %+v", last)
	}
	// The token reads the application's service principal in its tenant.
	filter := "/v1.0/servicePrincipals?$filter=" + url.QueryEscape("appId eq '"+appID+"'")
	if status, list := f.do(t, http.MethodGet, filter, tok, ""); status != http.StatusOK ||
		!strings.Contains(asJSON(list), sp) {
		t.Fatalf("service principals: %d %v", status, list)
	}
	if status, list := f.do(t, http.MethodGet, filter, token, ""); status != http.StatusOK ||
		strings.Contains(asJSON(list), sp) {
		t.Fatalf("the operator's tenant lists the customer's service principal: %d %v", status, list)
	}
	if status, _ := f.do(t, http.MethodGet, "/v1.0/servicePrincipals?$filter=x", tok, ""); status != http.StatusBadRequest {
		t.Fatalf("another filter: %d", status)
	}
	if status, _ := f.signIn(t, appID, "wrong"); status != http.StatusUnauthorized {
		t.Fatalf("a wrong secret: %d", status)
	}
	// An expired password is refused with its own code.
	now = now.Add(49 * time.Hour)
	if status, out := f.signIn(t, appID, secret); status != http.StatusUnauthorized ||
		!strings.Contains(out["error_description"].(string), "AADSTS7000222") {
		t.Fatalf("expired: %d %v", status, out)
	}
	// A removed password is refused, and removing it again is a bad request.
	if status, _ := f.do(t, http.MethodPost, path+"/removePassword", token, `{"keyId":"`+key+`"}`); status != http.StatusNoContent {
		t.Fatalf("removePassword: %d", status)
	}
	if status, _ := f.do(t, http.MethodPost, path+"/removePassword", token, `{"keyId":"`+key+`"}`); status != http.StatusBadRequest {
		t.Fatalf("removePassword again: %d", status)
	}
	if status, out := f.signIn(t, appID, secret); status != http.StatusUnauthorized ||
		!strings.Contains(out["error_description"].(string), "AADSTS7000215") {
		t.Fatalf("removed: %d %v", status, out)
	}
	for _, p := range []string{"/addPassword", "/removePassword", "/federatedIdentityCredentials"} {
		if status, _ := f.do(t, http.MethodPost, path+p, token, `{`); status != http.StatusBadRequest {
			t.Errorf("%s with a body that is not JSON: %d", p, status)
		}
		if status, _ := f.do(t, http.MethodPost, "/v1.0/applications/gone"+p, token, `{}`); status != http.StatusNotFound {
			t.Errorf("%s of an unknown application: %d", p, status)
		}
		if status, _ := f.do(t, http.MethodPost, path+p, "", `{}`); status != http.StatusUnauthorized {
			t.Errorf("%s without a token: %d", p, status)
		}
	}
	// A password added without an end lives Graph's two years.
	status, pw = f.do(t, http.MethodPost, path+"/addPassword", token, `{"passwordCredential":{}}`)
	if got := f.fake.Passwords(id); status != http.StatusOK || len(got) != 1 || !got[0].EndDateTime.Equal(now.Truncate(time.Second).AddDate(2, 0, 0)) {
		t.Fatalf("default end: %d %+v", status, got)
	}
	// Deleting the application forgets its passwords.
	if status, _ := f.do(t, http.MethodDelete, path, token, ""); status != http.StatusNoContent {
		t.Fatalf("delete: %d", status)
	}
	if k, _ := pw["keyId"].(string); f.fake.Secret(k) != "" || f.fake.Passwords(id) != nil {
		t.Fatal("a deleted application's password survived")
	}
}

func TestUnitApplicationCredentials(t *testing.T) {
	f := start(t)
	token, id, appID := f.operator(t)
	path := "/v1.0/applications/" + id + "/federatedIdentityCredentials"
	cred := func(name, subject string) string {
		return `{"name":"` + name + `","issuer":"https://issuer","subject":"` + subject + `","audiences":["aud"]}`
	}
	if status, out := f.do(t, http.MethodGet, path, token, ""); status != http.StatusOK || asJSON(out["value"]) != "[]" {
		t.Fatalf("empty list: %d %v", status, out)
	}
	if status, _ := f.do(t, http.MethodPost, path, token, cred("one", "s1")); status != http.StatusCreated {
		t.Fatalf("add: %d", status)
	}
	for _, body := range []string{cred("one", "s2"), cred("two", "s1")} {
		if status, out := f.do(t, http.MethodPost, path, token, body); status != http.StatusConflict {
			t.Fatalf("a duplicate %s: %d %v", body, status, out)
		}
	}
	if status, _ := f.do(t, http.MethodPost, path, token, `{"name":"x","issuer":"i","subject":"s","audiences":[]}`); status != http.StatusBadRequest {
		t.Fatalf("no audience: %d", status)
	}
	for n := 2; n <= 20; n++ {
		if status, _ := f.do(t, http.MethodPost, path, token, cred("c"+string(rune('a'+n)), "s"+string(rune('a'+n)))); status != http.StatusCreated {
			t.Fatalf("credential %d: %d", n, status)
		}
	}
	if status, out := f.do(t, http.MethodPost, path, token, cred("full", "full")); status != http.StatusBadRequest {
		t.Fatalf("a 21st credential: %d %v", status, out)
	}
	if got := f.fake.CredentialsOf(id); len(got) != 20 || got[0].Name != "one" {
		t.Fatalf("credentials %+v", got)
	}
	if status, _ := f.do(t, http.MethodDelete, path+"/one", token, ""); status != http.StatusNoContent {
		t.Fatalf("delete: %d", status)
	}
	if status, _ := f.do(t, http.MethodDelete, path+"/one", token, ""); status != http.StatusNotFound {
		t.Fatalf("delete again: %d", status)
	}
	if status, _ := f.do(t, http.MethodGet, "/v1.0/applications/gone/federatedIdentityCredentials", token, ""); status != http.StatusNotFound {
		t.Fatalf("an unknown application's: %d", status)
	}
	if status, _ := f.do(t, http.MethodDelete, "/v1.0/applications/gone/federatedIdentityCredentials/x", token, ""); status != http.StatusNotFound {
		t.Fatalf("an unknown application's delete: %d", status)
	}
	// A consented application's credentials are matched as a client's are.
	f.fake.Consent(customer, appID)
	status, out := f.do(t, http.MethodPost, "/"+customer+"/oauth2/v2.0/token", "", url.Values{
		"grant_type": {"client_credentials"}, "client_id": {appID},
		"client_assertion_type": {"urn:ietf:params:oauth:client-assertion-type:jwt-bearer"},
		"client_assertion":      {"not.a.jwt"},
	}.Encode())
	if status != http.StatusUnauthorized || !strings.Contains(out["error_description"].(string), "AADSTS50027") {
		t.Fatalf("a malformed assertion: %d %v", status, out)
	}
	if status, _ := f.do(t, http.MethodDelete, "/v1.0/applications/"+id, token, ""); status != http.StatusNoContent {
		t.Fatalf("delete the application: %d", status)
	}
	if got := f.fake.CredentialsOf(id); len(got) != 0 {
		t.Fatalf("a deleted application's credentials survived: %+v", got)
	}
	if status, _ := f.signIn(t, appID, "x"); status != http.StatusBadRequest {
		t.Fatalf("a deleted application signs in: %d", status)
	}
}

// asJSON is v as JSON text, for a containment check.
func asJSON(v any) string {
	b, _ := json.Marshal(v) //nolint:errchkjson // a test's decoded JSON marshals
	return string(b)
}
