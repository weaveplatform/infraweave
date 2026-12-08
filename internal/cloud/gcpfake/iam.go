package gcpfake

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"sync/atomic"

	"github.com/go-chi/chi/v5"
)

// ServiceAccount is an account the fake's IAM created, as IAM's REST
// resource holds it.
type ServiceAccount struct {
	Name        string `json:"name"`
	ProjectID   string `json:"projectId"`
	UniqueID    string `json:"uniqueId"`
	Email       string `json:"email"`
	DisplayName string `json:"displayName,omitempty"`
	Description string `json:"description,omitempty"`
}

// accountID is the form IAM takes a new account's ID in: 6 to 30
// characters, lower-case letters, digits and hyphens, starting with a
// letter and not ending with a hyphen.
var accountID = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)

// uniqueIDs numbers the accounts every fake creates, so no two share a
// unique ID, which IAM writes as 21 decimal digits.
var uniqueIDs atomic.Int64

// Created returns the accounts the fake's IAM holds, by email.
func (f *Fake) Created() []ServiceAccount {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]ServiceAccount, 0, len(f.created))
	for _, a := range f.created {
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b ServiceAccount) int { return cmp.Compare(a.Email, b.Email) })
	return out
}

// admin authorizes an IAM operation on project for the request's bearer,
// answering a refusal and reporting false when it is not the
// installation's or names another project.
func (f *Fake) admin(w http.ResponseWriter, r *http.Request, c *Call) bool {
	f.mu.Lock()
	installation := f.installation(bearer(r))
	f.mu.Unlock()
	switch {
	case !installation:
		c.Status, c.Error = gcpError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Request had invalid authentication credentials.")
		return false
	case c.Project != f.opts.Project:
		c.Status, c.Error = gcpError(w, http.StatusForbidden, "PERMISSION_DENIED",
			fmt.Sprintf("Permission 'iam.serviceAccounts.create' denied on resource (or it may not exist) in project %s.", c.Project))
		return false
	}
	return true
}

// create answers IAM's serviceAccounts.create: 409 ALREADY_EXISTS for an
// account ID the project holds, 400 INVALID_ARGUMENT for one IAM refuses.
func (f *Fake) create(w http.ResponseWriter, r *http.Request) {
	c := Call{Action: "create", Project: chi.URLParam(r, "project")}
	defer func() { f.record(c) }()
	if f.faulted(w, r, &c) || !f.admin(w, r, &c) {
		return
	}
	var body struct {
		AccountID      string         `json:"accountId"`
		ServiceAccount ServiceAccount `json:"serviceAccount"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !accountID.MatchString(body.AccountID) {
		c.Status, c.Error = gcpError(w, http.StatusBadRequest, "INVALID_ARGUMENT", "Invalid account ID.")
		return
	}
	email := body.AccountID + "@" + c.Project + ".iam.gserviceaccount.com"
	c.ServiceAccount = email
	f.mu.Lock()
	_, taken := f.created[email]
	a := ServiceAccount{
		Name: "projects/" + c.Project + "/serviceAccounts/" + email, ProjectID: c.Project,
		UniqueID: fmt.Sprintf("2%020d", uniqueIDs.Add(1)), Email: email,
		DisplayName: body.ServiceAccount.DisplayName, Description: body.ServiceAccount.Description,
	}
	if !taken {
		f.created[email] = a
	}
	f.mu.Unlock()
	if taken {
		c.Status, c.Error = gcpError(w, http.StatusConflict, "ALREADY_EXISTS",
			"Service account "+body.AccountID+" already exists within project projects/"+c.Project+".")
		return
	}
	c.Status = http.StatusOK
	writeJSON(w, http.StatusOK, a)
}

// get answers IAM's serviceAccounts.get.
func (f *Fake) get(w http.ResponseWriter, r *http.Request) {
	c := Call{Action: "get", Project: chi.URLParam(r, "project"), ServiceAccount: chi.URLParam(r, "account")}
	defer func() { f.record(c) }()
	if f.faulted(w, r, &c) || !f.admin(w, r, &c) {
		return
	}
	f.mu.Lock()
	a, ok := f.created[c.ServiceAccount]
	f.mu.Unlock()
	if !ok {
		c.Status, c.Error = gcpError(w, http.StatusNotFound, "NOT_FOUND", "Unknown service account")
		return
	}
	c.Status = http.StatusOK
	writeJSON(w, http.StatusOK, a)
}

// remove answers IAM's serviceAccounts.delete.
func (f *Fake) remove(w http.ResponseWriter, r *http.Request) {
	c := Call{Action: "delete", Project: chi.URLParam(r, "project"), ServiceAccount: chi.URLParam(r, "account")}
	defer func() { f.record(c) }()
	if f.faulted(w, r, &c) || !f.admin(w, r, &c) {
		return
	}
	f.mu.Lock()
	_, ok := f.created[c.ServiceAccount]
	delete(f.created, c.ServiceAccount)
	f.mu.Unlock()
	if !ok {
		c.Status, c.Error = gcpError(w, http.StatusNotFound, "NOT_FOUND", "Unknown service account")
		return
	}
	c.Status = http.StatusOK
	writeJSON(w, http.StatusOK, map[string]any{})
}
