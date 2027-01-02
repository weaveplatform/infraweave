package entrafake

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// PasswordCredential is a password of an application as Graph lists it:
// its key ID, its display name, the last characters of its value as its
// hint, and when it starts and expires. Its value is answered once, by
// addPassword.
type PasswordCredential struct {
	KeyID         string    `json:"keyId"`
	DisplayName   string    `json:"displayName"`
	Hint          string    `json:"hint"`
	StartDateTime time.Time `json:"startDateTime"`
	EndDateTime   time.Time `json:"endDateTime"`
}

// maxCredentials is how many federated identity credentials Graph lets
// an application hold.
const maxCredentials = 20

// Consent records that tenant's admin consented to the application whose
// client ID is appID, giving it a service principal there, and answers
// the service principal's object ID; consenting again keeps it.
func (f *Fake) Consent(tenant, appID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.consents[tenant] == nil {
		f.consents[tenant] = map[string]string{}
	}
	if sp, ok := f.consents[tenant][appID]; ok {
		return sp
	}
	sp := uuid.NewString()
	f.consents[tenant][appID] = sp
	return sp
}

// Passwords are the passwords of the application whose object ID is id,
// oldest first.
func (f *Fake) Passwords(id string) []PasswordCredential {
	f.mu.Lock()
	defer f.mu.Unlock()
	if a, ok := f.apps[id]; ok {
		return slices.Clone(a.PasswordCredentials)
	}
	return nil
}

// Secret is the value of the password key, empty for one the fake does
// not hold.
func (f *Fake) Secret(key string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.secrets[key]
}

// CredentialsOf are the federated identity credentials of the application
// whose object ID is id, in the order they were added.
func (f *Fake) CredentialsOf(id string) []FederatedCredential {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.Clone(f.appCredentials[id])
	for n := range out {
		out[n].Audiences = slices.Clone(out[n].Audiences)
	}
	return out
}

// consented is the application of client ID appID as a client of tenant,
// whose admin consented to it, with its passwords and federated
// credentials; f.mu is held.
func (f *Fake) consented(tenant, appID string) (client, bool) {
	if _, ok := f.consents[tenant][appID]; !ok {
		return client{}, false
	}
	for _, a := range f.apps {
		if a.AppID != appID {
			continue
		}
		c := client{federated: slices.Clone(f.appCredentials[a.ID]), passwords: map[string]PasswordCredential{}}
		for _, p := range a.PasswordCredentials {
			c.passwords[p.KeyID] = p
		}
		return c, true
	}
	return client{}, false
}

// password is the key ID of the password among passwords whose value is
// secret and which has not expired on the fake's clock, or Entra's
// refusal.
func (f *Fake) password(passwords map[string]PasswordCredential, secret string) (string, error) {
	now := f.verifier.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	for key, p := range passwords {
		if f.secrets[key] != secret || secret == "" {
			continue
		}
		if !now.Before(p.EndDateTime) {
			return "", errAssertion("AADSTS7000222: The provided client secret keys for app are expired.")
		}
		return key, nil
	}
	return "", errAssertion("AADSTS7000215: Invalid client secret provided.")
}

// application authenticates a Graph request for the application in the
// path and answers it, or answers the refusal and ok false.
func (f *Fake) application(w http.ResponseWriter, r *http.Request, c *Call) (Application, bool) {
	if ok, _ := f.graph(w, r, c); !ok {
		return Application{}, false
	}
	return f.find(w, chi.URLParam(r, "id"), c)
}

// addPassword adds a password with the body's displayName and
// endDateTime, Graph's default of two years when absent, and answers it
// with its value.
func (f *Fake) addPassword(w http.ResponseWriter, r *http.Request) {
	c := Call{Method: r.Method, Path: r.URL.Path}
	defer func() { f.record(c) }()
	app, ok := f.application(w, r, &c)
	if !ok {
		return
	}
	var in struct {
		Credential struct {
			DisplayName string     `json:"displayName"`
			EndDateTime *time.Time `json:"endDateTime"`
		} `json:"passwordCredential"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		c.Status = graphError(w, http.StatusBadRequest, "BadRequest", "The request body is not JSON.")
		return
	}
	now := f.verifier.Now().UTC().Truncate(time.Second)
	value := random(20)
	p := PasswordCredential{
		KeyID: uuid.NewString(), DisplayName: in.Credential.DisplayName, Hint: value[:3],
		StartDateTime: now, EndDateTime: now.AddDate(2, 0, 0),
	}
	if in.Credential.EndDateTime != nil {
		p.EndDateTime = in.Credential.EndDateTime.UTC()
	}
	f.mu.Lock()
	if a, ok := f.apps[app.ID]; ok {
		a.PasswordCredentials = append(a.PasswordCredentials, p)
		f.secrets[p.KeyID] = value
	}
	f.mu.Unlock()
	c.Status = http.StatusOK
	writeJSON(w, http.StatusOK, map[string]any{
		"keyId": p.KeyID, "displayName": p.DisplayName, "hint": p.Hint, "secretText": value,
		"startDateTime": p.StartDateTime, "endDateTime": p.EndDateTime,
	})
}

// removePassword removes the password the body's keyId names.
func (f *Fake) removePassword(w http.ResponseWriter, r *http.Request) {
	c := Call{Method: r.Method, Path: r.URL.Path}
	defer func() { f.record(c) }()
	app, ok := f.application(w, r, &c)
	if !ok {
		return
	}
	var in struct {
		KeyID string `json:"keyId"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		c.Status = graphError(w, http.StatusBadRequest, "BadRequest", "The request body is not JSON.")
		return
	}
	f.mu.Lock()
	removed := false
	if a, ok := f.apps[app.ID]; ok {
		n := len(a.PasswordCredentials)
		a.PasswordCredentials = slices.DeleteFunc(a.PasswordCredentials, func(p PasswordCredential) bool {
			return p.KeyID == in.KeyID
		})
		removed = len(a.PasswordCredentials) < n
		delete(f.secrets, in.KeyID)
	}
	f.mu.Unlock()
	if !removed {
		c.Status = graphError(w, http.StatusBadRequest, "Request_BadRequest",
			"No password credential found with keyId '"+in.KeyID+"'.")
		return
	}
	c.Status = http.StatusNoContent
	w.WriteHeader(http.StatusNoContent)
}

// listCredentials answers the application's federated identity
// credentials.
func (f *Fake) listCredentials(w http.ResponseWriter, r *http.Request) {
	c := Call{Method: r.Method, Path: r.URL.Path}
	defer func() { f.record(c) }()
	app, ok := f.application(w, r, &c)
	if !ok {
		return
	}
	creds := f.CredentialsOf(app.ID)
	if creds == nil {
		creds = []FederatedCredential{}
	}
	c.Status = http.StatusOK
	writeJSON(w, http.StatusOK, map[string]any{"value": creds})
}

// addCredential adds the body's federated identity credential, which
// names one audience, a name no other credential of the application
// holds and an issuer and subject no other holds together.
func (f *Fake) addCredential(w http.ResponseWriter, r *http.Request) {
	c := Call{Method: r.Method, Path: r.URL.Path}
	defer func() { f.record(c) }()
	app, ok := f.application(w, r, &c)
	if !ok {
		return
	}
	var in FederatedCredential
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		c.Status = graphError(w, http.StatusBadRequest, "BadRequest", "The request body is not JSON.")
		return
	}
	if in.Name == "" || in.Issuer == "" || in.Subject == "" || len(in.Audiences) != 1 {
		c.Status = graphError(w, http.StatusBadRequest, "Request_BadRequest",
			"A federated identity credential needs a name, an issuer, a subject and one audience.")
		return
	}
	f.mu.Lock()
	held := f.appCredentials[app.ID]
	taken := slices.ContainsFunc(held, func(h FederatedCredential) bool {
		return h.Name == in.Name || (h.Issuer == in.Issuer && h.Subject == in.Subject)
	})
	full := len(held) >= maxCredentials
	if !taken && !full {
		f.appCredentials[app.ID] = append(held, in)
	}
	f.mu.Unlock()
	switch {
	case taken:
		c.Status = graphError(w, http.StatusConflict, "Request_MultipleObjectsWithSameKeyValue",
			"FederatedIdentityCredential with name "+in.Name+" or its issuer and subject already exists.")
	case full:
		c.Status = graphError(w, http.StatusBadRequest, "Request_BadRequest",
			"An application can hold at most 20 federated identity credentials.")
	default:
		c.Status = http.StatusCreated
		writeJSON(w, http.StatusCreated, in)
	}
}

// deleteCredential deletes the federated identity credential the path
// names.
func (f *Fake) deleteCredential(w http.ResponseWriter, r *http.Request) {
	c := Call{Method: r.Method, Path: r.URL.Path}
	defer func() { f.record(c) }()
	app, ok := f.application(w, r, &c)
	if !ok {
		return
	}
	name := chi.URLParam(r, "name")
	f.mu.Lock()
	n := len(f.appCredentials[app.ID])
	f.appCredentials[app.ID] = slices.DeleteFunc(f.appCredentials[app.ID], func(h FederatedCredential) bool { return h.Name == name })
	gone := len(f.appCredentials[app.ID]) == n
	f.mu.Unlock()
	if gone {
		c.Status = graphError(w, http.StatusNotFound, "Request_ResourceNotFound",
			"Resource '"+name+"' does not exist or one of its queried reference-property objects are not present.")
		return
	}
	c.Status = http.StatusNoContent
	w.WriteHeader(http.StatusNoContent)
}

// servicePrincipals answers the service principal in the token's tenant
// of the application a $filter of appId eq a quoted string names, none
// when that tenant has not consented to it.
func (f *Fake) servicePrincipals(w http.ResponseWriter, r *http.Request) {
	c := Call{Method: r.Method, Path: r.URL.Path}
	defer func() { f.record(c) }()
	if ok, _ := f.graph(w, r, &c); !ok {
		return
	}
	appID, ok := appIDEq(r.URL.Query().Get("$filter"))
	if !ok {
		c.Status = graphError(w, http.StatusBadRequest, "Request_UnsupportedQuery",
			"Unsupported or invalid query filter clause specified for property 'appId' of resource 'ServicePrincipal'.")
		return
	}
	tok, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.mu.Lock()
	c.Tenant = f.tokens[tok].tenant
	sp, consented := f.consents[c.Tenant][appID]
	f.mu.Unlock()
	out := []map[string]any{}
	if consented {
		out = append(out, map[string]any{"id": sp, "appId": appID})
	}
	c.Status = http.StatusOK
	writeJSON(w, http.StatusOK, map[string]any{"value": out})
}

// appIDEq is the string a filter compares appId to with eq.
func appIDEq(filter string) (string, bool) {
	lit, ok := strings.CutPrefix(filter, "appId eq '")
	if !ok || !strings.HasSuffix(lit, "'") || strings.Contains(strings.TrimSuffix(lit, "'"), "'") {
		return "", false
	}
	return strings.TrimSuffix(lit, "'"), true
}
