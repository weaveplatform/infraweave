package azure

import (
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure/entrafake"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
)

// customer is a customer's tenant that consents to an integration's
// application.
const customer = "99999999-8888-7777-6666-555555555555"

func TestUnitPasswordsAndServicePrincipal(t *testing.T) {
	f := start(t)
	a := Applications{C: f.client()}
	ctx := t.Context()
	app, err := a.Create(ctx, "secrets")
	if err != nil {
		t.Fatal(err)
	}
	expires := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	pw, err := a.AddPassword(ctx, app.ObjectID, expires)
	if err != nil || pw.KeyID == "" || f.fake.Secret(pw.KeyID) != string(pw.Value) {
		t.Fatalf("add %+v, %v", pw, err)
	}
	held := f.fake.Passwords(app.ObjectID)
	if len(held) != 1 || held[0].DisplayName != passwordName || !held[0].EndDateTime.Equal(expires) {
		t.Fatalf("passwords %+v", held)
	}
	if keys, err := a.Passwords(ctx, app.ObjectID); err != nil || !slices.Equal(keys, []string{pw.KeyID}) {
		t.Fatalf("listed %v, %v", keys, err)
	}
	// Before consent the customer's tenant refuses the application.
	if _, err := a.ServicePrincipal(ctx, customer, app.AppID, pw.Value); err == nil {
		t.Fatal("an application without consent read its service principal")
	}
	sp := f.fake.Consent(customer, app.AppID)
	if got, err := a.ServicePrincipal(ctx, customer, app.AppID, pw.Value); err != nil || got != sp {
		t.Fatalf("service principal %q, %v, want %q", got, err, sp)
	}
	if _, err := a.ServicePrincipal(ctx, customer, app.AppID, "wrong"); err == nil ||
		strings.Contains(err.Error(), "wrong") || strings.Contains(err.Error(), string(pw.Value)) {
		t.Fatalf("a wrong secret: %v", err)
	}
	if err := a.RemovePassword(ctx, app.ObjectID, pw.KeyID); err != nil {
		t.Fatal(err)
	}
	// A password gone already, or an application gone, is removed.
	if err := a.RemovePassword(ctx, app.ObjectID, pw.KeyID); err != nil {
		t.Fatalf("removed again: %v", err)
	}
	if err := a.RemovePassword(ctx, "gone", "key"); err != nil {
		t.Fatalf("an application gone: %v", err)
	}
	if _, err := a.AddPassword(ctx, "gone", expires); err == nil {
		t.Fatal("a password added to no application")
	}
	if _, err := a.Passwords(ctx, "gone"); err == nil {
		t.Fatal("the passwords of no application")
	}
	// A failure Graph answers is no removal.
	f.fake.RetryAfter(0)
	f.fake.FailNext(entrafake.FaultUnavailable, 1<<30)
	c := New(f.set, Options{Backoff: time.Millisecond, Deadline: 50 * time.Millisecond})
	if err := c.RemovePassword(ctx, app.ObjectID, "key"); err == nil {
		t.Fatal("an unavailable Graph removed a password")
	}
	f.fake.Reset()
	// A CA that cannot be read fails before any request.
	broken := f.set
	broken.CAFile = filepath.Join(t.TempDir(), "missing.pem")
	if _, err := New(broken, Options{}).ServicePrincipal(ctx, customer, app.AppID, "x"); err == nil {
		t.Fatal("a missing CA read a service principal")
	}
}

func TestUnitRemovePasswordStillHeld(t *testing.T) {
	fake := entrafake.New()
	fake.AddSecret(tenant, client, secret)
	set := wrapped(t, fake, func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/removePassword") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"Request_BadRequest","message":"no"}}`))
			return true
		}
		return false
	})
	c := New(set, Options{Backoff: time.Millisecond, Deadline: 5 * time.Second})
	ctx := t.Context()
	app, err := c.CreateApplication(ctx, "held")
	if err != nil {
		t.Fatal(err)
	}
	pw, err := c.AddPassword(ctx, app.ObjectID, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	// Graph refused, and the password is still listed: the refusal stands.
	var g *GraphError
	if err := c.RemovePassword(ctx, app.ObjectID, pw.KeyID); !errors.As(err, &g) || g.Status != http.StatusBadRequest {
		t.Fatalf("err = %v", err)
	}
}

func TestUnitFederatedCredentials(t *testing.T) {
	f := start(t)
	a := Applications{C: f.client()}
	ctx := t.Context()
	app, err := a.Create(ctx, "federated")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := a.FederatedCredentials(ctx, app.ObjectID); err != nil || len(got) != 0 {
		t.Fatalf("none = %+v, %v", got, err)
	}
	cred := integration.FederatedCredential{
		Name: "infraweave-1", Issuer: "https://issuer", Subject: "sub", Audience: "aud", Description: "runs",
	}
	if err := a.AddFederatedCredential(ctx, app.ObjectID, cred); err != nil {
		t.Fatal(err)
	}
	// A retried add finds it held.
	if err := a.AddFederatedCredential(ctx, app.ObjectID, cred); err != nil {
		t.Fatalf("again: %v", err)
	}
	// Another name for the same issuer and subject is refused.
	other := cred
	other.Name = "infraweave-2"
	if err := a.AddFederatedCredential(ctx, app.ObjectID, other); err == nil {
		t.Fatal("a second credential for one subject")
	}
	got, err := a.FederatedCredentials(ctx, app.ObjectID)
	if err != nil || len(got) != 1 || got[0] != cred {
		t.Fatalf("listed %+v, %v", got, err)
	}
	if held := f.fake.CredentialsOf(app.ObjectID); len(held) != 1 || !slices.Equal(held[0].Audiences, []string{"aud"}) {
		t.Fatalf("held %+v", held)
	}
	if err := a.DeleteFederatedCredential(ctx, app.ObjectID, cred.Name); err != nil {
		t.Fatal(err)
	}
	if err := a.DeleteFederatedCredential(ctx, app.ObjectID, cred.Name); err != nil {
		t.Fatalf("deleted again: %v", err)
	}
	if _, err := a.FederatedCredentials(ctx, "gone"); err == nil {
		t.Fatal("the credentials of no application")
	}
	f.fake.RetryAfter(0)
	f.fake.FailNext(entrafake.FaultUnavailable, 1<<30)
	c := Applications{C: New(f.set, Options{Backoff: time.Millisecond, Deadline: 50 * time.Millisecond})}
	if err := c.DeleteFederatedCredential(ctx, app.ObjectID, "x"); err == nil {
		t.Fatal("an unavailable Graph deleted a credential")
	}
	if err := c.AddFederatedCredential(ctx, app.ObjectID, cred); err == nil {
		t.Fatal("an unavailable Graph added a credential")
	}
}

// TestUnitCredentialsMalformed checks that an answer the client cannot
// read is a malformed answer.
func TestUnitCredentialsMalformed(t *testing.T) {
	fake := entrafake.New()
	fake.AddSecret(tenant, client, secret)
	set := wrapped(t, fake, func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case strings.HasSuffix(r.URL.Path, "/addPassword"),
			strings.HasSuffix(r.URL.Path, "/federatedIdentityCredentials"),
			r.URL.Path == "/v1.0/servicePrincipals",
			r.URL.Path == "/v1.0/applications/obj" && r.Method == http.MethodGet:
			fake.ServeHTTP(httptest.NewRecorder(), r)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[`))
			return true
		}
		return false
	})
	fake.AddSecret(customer, "app", "s")
	c := New(set, Options{Backoff: time.Millisecond, Deadline: 5 * time.Second})
	ctx := t.Context()
	_, addErr := c.AddPassword(ctx, "obj", time.Now())
	_, listErr := c.Passwords(ctx, "obj")
	_, credErr := c.FederatedCredentials(ctx, "obj")
	_, spErr := c.ServicePrincipal(ctx, customer, "app", "s")
	for n, err := range []error{addErr, listErr, credErr, spErr} {
		var g *GraphError
		if !errors.As(err, &g) || g.Code != "MalformedAnswer" {
			t.Errorf("call %d: %v, want a malformed answer", n, err)
		}
	}
}

// wrapped serves fake over TLS behind override, which answers a request
// itself when it returns true, and answers settings that reach it.
func wrapped(t *testing.T, fake *entrafake.Fake, override func(http.ResponseWriter, *http.Request) bool) Settings {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !override(w, r) {
			fake.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AZURE_TOKEN_CREDENTIALS", "EnvironmentCredential")
	t.Setenv("AZURE_TENANT_ID", tenant)
	t.Setenv("AZURE_CLIENT_ID", client)
	t.Setenv("AZURE_CLIENT_SECRET", secret)
	return Settings{TenantID: tenant, ClientID: client, AuthorityHost: srv.URL, GraphEndpoint: srv.URL, CAFile: ca}
}

// Graph answers 404 for an application it has yet to replicate, which the
// installation reads and writes the federated credentials of as soon as
// it has created it.
func TestUnitFederatedCredentialsOfAnApplicationGraphHasYetToReplicate(t *testing.T) {
	f := start(t)
	a := Applications{C: f.client()}
	ctx := t.Context()
	f.fake.DelayReplication(2)
	listed, err := a.Create(ctx, "listed-at-once")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := a.FederatedCredentials(ctx, listed.ObjectID); err != nil || len(got) != 0 {
		t.Fatalf("the credentials of a just-created application: %+v, %v", got, err)
	}
	added, err := a.Create(ctx, "added-to-at-once")
	if err != nil {
		t.Fatal(err)
	}
	cred := integration.FederatedCredential{Name: "infraweave-1", Issuer: "https://issuer", Subject: "sub", Audience: "aud"}
	if err := a.AddFederatedCredential(ctx, added.ObjectID, cred); err != nil {
		t.Fatalf("a credential added to a just-created application: %v", err)
	}
	if held := f.fake.CredentialsOf(added.ObjectID); len(held) != 1 || held[0].Name != cred.Name {
		t.Errorf("held %+v", held)
	}
	// A password of an application a replica does not hold is not taken for
	// one that is gone.
	f.fake.DelayReplication(0)
	kept, err := a.Create(ctx, "removed-from-at-once")
	if err != nil {
		t.Fatal(err)
	}
	pw, err := a.AddPassword(ctx, kept.ObjectID, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	f.fake.HideApplication(kept.ObjectID, 2)
	if err := a.RemovePassword(ctx, kept.ObjectID, pw.KeyID); err == nil {
		t.Fatal("a password the application holds was answered as removed")
	}
	if err := a.RemovePassword(ctx, kept.ObjectID, pw.KeyID); err != nil {
		t.Fatal(err)
	}
	if keys, err := a.Passwords(ctx, kept.ObjectID); err != nil || len(keys) != 0 {
		t.Fatalf("the application still holds the passwords %v, %v", keys, err)
	}
	// An application that stays not found is still answered as not found.
	before := len(f.graphCalls())
	if _, err := a.FederatedCredentials(ctx, "gone"); err == nil {
		t.Fatal("the credentials of no application")
	}
	if n := len(f.graphCalls()) - before; n != 1+replicationRetries {
		t.Errorf("%d reads of an application that stays not found, want %d", n, 1+replicationRetries)
	}
}
