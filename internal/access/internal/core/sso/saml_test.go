package sso_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/orgadmin"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/organization"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/sso"
	featuresapi "github.com/weaveplatform/infraweave/internal/features/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// samlFake is sso.SAMLParty answering what a test sets: each Response is
// its issuer and the request it answers, separated by a space, and
// verifies to assertion unless assertErr is set.
type samlFake struct {
	entity    map[string]string
	entityErr error
	assertion sso.Assertion
	assertErr error
	metaErr   error
	startErr  error
	sp        sso.ServiceProvider
	requestID string
	relay     string
	n         int
}

func newSAMLFake() *samlFake {
	return &samlFake{entity: map[string]string{}, assertion: sso.Assertion{
		Issuer: "https://adfs.test/metadata", NameID: "alice-pid", NameIDFormat: sso.NameIDPersistentURI,
		SessionIndex: "si-1", Attributes: map[string][]string{"Teams": {"ops", "dev", "ops"}},
	}}
}

func (f *samlFake) IdentityProvider(_ context.Context, s sso.Settings, _ kernel.ULID) (string, error) {
	if f.entityErr != nil {
		return "", f.entityErr
	}
	if e, ok := f.entity[s.IDPMetadataURL+s.IDPMetadata]; ok {
		return e, nil
	}
	return "https://adfs.test/metadata", nil
}

func (f *samlFake) Metadata(_ context.Context, sp sso.ServiceProvider) ([]byte, error) {
	f.sp = sp
	return []byte("<EntityDescriptor entityID=\"" + sp.EntityID + "\"/>"), f.metaErr
}

func (f *samlFake) AuthnRequest(_ context.Context, sp sso.ServiceProvider, relay string) (string, string, error) {
	f.n++
	f.sp, f.relay, f.requestID = sp, relay, fmt.Sprintf("id-%d", f.n)
	return "https://adfs.test/sso?SAMLRequest=x&RelayState=" + relay, f.requestID, f.startErr
}

func (f *samlFake) Assertion(_ context.Context, sp sso.ServiceProvider, response, requestID string) (sso.Assertion, error) {
	f.sp = sp
	if f.assertErr != nil {
		return sso.Assertion{}, f.assertErr
	}
	if response != "https://adfs.test/metadata "+requestID {
		return sso.Assertion{}, fmt.Errorf("%w: the Response answers another request", sso.ErrToken)
	}
	return f.assertion, nil
}

func (f *samlFake) Peek(response string) (string, string, error) {
	if response == "garbage" {
		return "", "", errors.New("not a Response")
	}
	var issuer, inResponseTo string
	_, _ = fmt.Sscan(response, &issuer, &inResponseTo)
	return issuer, inResponseTo, nil
}

// samlStarted starts a SAML sign-in through w's SAML provider and answers
// its RelayState and cookie.
func (w *signInWorld) samlStarted(t *testing.T, in sso.Start) (string, string) {
	t.Helper()
	in.Organization, in.Provider = "acme", w.samlP.ID.String()
	st, err := w.svc.Start(t.Context(), in)
	if err != nil {
		t.Fatalf("Start: %v", err)
	}
	if !st.CrossSite || st.Location != "https://adfs.test/sso?SAMLRequest=x&RelayState="+w.saml.relay {
		t.Fatalf("started %+v", st)
	}
	return w.saml.relay, st.Cookie
}

func TestUnitSAMLSignIn(t *testing.T) {
	ctx := t.Context()
	w := newSignInWorld(t)
	relay, cookie := w.samlStarted(t, sso.Start{ReturnTo: "/stacks"})
	r := w.st.reqs[0]
	if r.Nonce != w.saml.requestID || !slices.Equal(r.StateHash, digest(relay)) || !slices.Equal(r.BrowserHash, digest(cookie)) ||
		r.ProviderID != w.samlP.ID || r.Purpose != sso.PurposeSignIn {
		t.Errorf("stored %+v", r)
	}
	if w.saml.sp.EntityID != "https://iw.test/auth/saml/acme/metadata" || w.saml.sp.ACSURL != "https://iw.test/auth/saml/acme/acs" ||
		string(w.saml.sp.Key) != "client-secret" || w.saml.sp.Provider.ID != w.samlP.ID {
		t.Errorf("service provider %+v", w.saml.sp)
	}
	in, err := w.svc.ACS(ctx, sso.ACS{
		Organization: "acme", Response: "https://adfs.test/metadata " + r.Nonce, RelayState: relay, Cookie: cookie,
		IP: "192.0.2.1",
	})
	if err != nil {
		t.Fatal(err)
	}
	rec := w.st.recs[0]
	if in.ReturnTo != "/stacks" || rec.Provider.ID != w.samlP.ID || rec.Identity.Subject != "alice-pid" ||
		rec.Identity.Login != "alice-pid" || !slices.Equal(rec.Identity.Groups, []string{"ops", "dev"}) ||
		rec.Identity.SID != "si-1" {
		t.Errorf("signed in %+v from %+v", in, rec)
	}
	if _, err := w.svc.ACS(ctx, sso.ACS{
		Organization: "acme", Response: "https://adfs.test/metadata " + r.Nonce, RelayState: relay, Cookie: cookie,
	}); !errors.Is(err, sso.ErrRequest) {
		t.Errorf("the request again = %v", err)
	}

	relay, cookie = w.samlStarted(t, sso.Start{Purpose: "enable", By: w.principal(kernel.PrincipalUser, w.admin)})
	if _, err := w.svc.ACS(ctx, sso.ACS{
		Organization: "acme", Response: "https://adfs.test/metadata " + w.saml.requestID, RelayState: relay, Cookie: cookie,
		By: w.principal(kernel.PrincipalUser, w.admin),
	}); err != nil {
		t.Fatalf("enable: %v", err)
	}
	if rec := w.st.recs[len(w.st.recs)-1]; rec.Enable == nil {
		t.Errorf("an enabling sign-in enabled nothing: %+v", rec)
	}
}

func TestUnitSAMLSignInRefusals(t *testing.T) {
	for name, c := range map[string]struct {
		change func(*signInWorld, *sso.ACS)
		want   error
	}{
		"unknown organization": {change: func(_ *signInWorld, in *sso.ACS) { in.Organization = "other" }, want: port.ErrNotFound},
		"not a Response":       {change: func(_ *signInWorld, in *sso.ACS) { in.Response = "garbage" }, want: sso.ErrToken},
		"no RelayState":        {change: func(_ *signInWorld, in *sso.ACS) { in.RelayState = "" }, want: sso.ErrRequest},
		"no cookie":            {change: func(_ *signInWorld, in *sso.ACS) { in.Cookie = "" }, want: sso.ErrRequest},
		"another browser":      {change: func(_ *signInWorld, in *sso.ACS) { in.Cookie = "other" }, want: sso.ErrRequest},
		"store down":           {change: func(w *signInWorld, _ *sso.ACS) { w.st.fail = "ConsumeSignInRequest" }, want: errDown},
		"provider gone": {change: func(w *signInWorld, _ *sso.ACS) {
			w.st.ps = w.st.ps[:2]
		}, want: sso.ErrNotOffered},
		"provider read fails": {change: func(w *signInWorld, _ *sso.ACS) { w.st.fail = "Provider" }, want: errDown},
		"key read fails":      {change: func(w *signInWorld, _ *sso.ACS) { w.st.fail = "ProviderSecret" }, want: errDown},
		"another organization's request": {change: func(w *signInWorld, _ *sso.ACS) {
			w.st.reqs[0].OrganizationID = kernel.NewOrganizationID()
		}, want: sso.ErrRequest},
		"an OIDC request": {change: func(w *signInWorld, _ *sso.ACS) { w.st.reqs[0].ProviderID = w.on.ID }, want: sso.ErrRequest},
		"another request's Response": {change: func(_ *signInWorld, in *sso.ACS) {
			in.Response = "https://adfs.test/metadata id-other"
		}, want: sso.ErrToken},
		"refused assertion": {change: func(w *signInWorld, _ *sso.ACS) {
			w.saml.assertErr = fmt.Errorf("%w: replayed", sso.ErrToken)
		}, want: sso.ErrToken},
		"no subject": {change: func(w *signInWorld, _ *sso.ACS) {
			w.saml.assertion.NameIDFormat = sso.NameIDTransientURI
		}, want: sso.ErrToken},
	} {
		t.Run(name, func(t *testing.T) {
			w := newSignInWorld(t)
			relay, cookie := w.samlStarted(t, sso.Start{})
			in := sso.ACS{
				Organization: "acme", Response: "https://adfs.test/metadata " + w.saml.requestID,
				RelayState: relay, Cookie: cookie,
			}
			c.change(w, &in)
			if _, err := w.svc.ACS(t.Context(), in); !errors.Is(err, c.want) {
				t.Errorf("ACS = %v, want %v", err, c.want)
			}
			if len(w.st.recs) != 0 {
				t.Errorf("a refused Response signed in %+v", w.st.recs)
			}
		})
	}
}

func TestUnitSAMLStartRefusals(t *testing.T) {
	w := newSignInWorld(t)
	w.saml.startErr = errors.New("no metadata")
	if _, err := w.svc.Start(t.Context(), sso.Start{Organization: "acme", Provider: w.samlP.ID.String()}); !errors.Is(err, sso.ErrProvider) {
		t.Errorf("an identity provider without metadata = %v", err)
	}
	w = newSignInWorld(t)
	w.st.fail = "ProviderSecret"
	if _, err := w.svc.Start(t.Context(), sso.Start{Organization: "acme", Provider: w.samlP.ID.String()}); !errors.Is(err, errDown) {
		t.Errorf("an unreadable key = %v", err)
	}
	w = newSignInWorld(t)
	w.st.fail = "CreateSignInRequest"
	if _, err := w.svc.Start(t.Context(), sso.Start{Organization: "acme", Provider: w.samlP.ID.String()}); !errors.Is(err, errDown) {
		t.Errorf("a store that is down = %v", err)
	}
	w = newSignInWorld(t)
	w.feat.refused = []string{"saml-sso"}
	_, err := w.svc.Start(t.Context(), sso.Start{Organization: "acme", Provider: w.samlP.ID.String()})
	if r, ok := errors.AsType[*featuresapi.Refusal](err); !ok || r.Feature != "saml-sso" {
		t.Errorf("a tier without saml-sso: %v", err)
	}
}

func TestUnitSAMLUnsolicited(t *testing.T) {
	ctx := t.Context()
	w := newSignInWorld(t)
	_, err := w.svc.ACS(ctx, sso.ACS{Organization: "acme", Response: "https://adfs.test/metadata"})
	u, ok := errors.AsType[*sso.Unsolicited](err)
	if !ok || u.Path != "/auth/login/acme/"+w.samlP.ID.String() || u.Error() == "" {
		t.Fatalf("an unsolicited Response = %v", err)
	}
	if _, err := w.svc.ACS(ctx, sso.ACS{Organization: "acme", Response: "https://other.test/metadata"}); !errors.Is(err, sso.ErrNotOffered) {
		t.Errorf("an unknown issuer = %v", err)
	}
	w.saml.entityErr = errors.New("unreadable")
	if _, err := w.svc.ACS(ctx, sso.ACS{Organization: "acme", Response: "https://adfs.test/metadata"}); !errors.Is(err, sso.ErrNotOffered) {
		t.Errorf("unreadable metadata = %v", err)
	}
	w.st.fail = "Providers"
	if _, err := w.svc.ACS(ctx, sso.ACS{Organization: "acme", Response: "https://adfs.test/metadata"}); !errors.Is(err, errDown) {
		t.Errorf("a store that is down = %v", err)
	}
	if len(w.st.recs) != 0 || len(w.st.reqs) != 0 {
		t.Errorf("an unsolicited Response signed in %+v or started %+v", w.st.recs, w.st.reqs)
	}
}

func TestUnitSAMLMetadata(t *testing.T) {
	ctx := t.Context()
	w := newSignInWorld(t)
	if _, err := w.svc.SAMLMetadata(ctx, "acme"); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("no default SAML provider = %v", err)
	}
	w.st.ps[2].Default = true
	md, err := w.svc.SAMLMetadata(ctx, "acme")
	if err != nil || string(md) != `<EntityDescriptor entityID="https://iw.test/auth/saml/acme/metadata"/>` {
		t.Errorf("SAMLMetadata = %s, %v", md, err)
	}
	if _, err := w.svc.SAMLMetadata(ctx, "other"); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("an unknown organization = %v", err)
	}
	w.st.fail = "ProviderSecret"
	if _, err := w.svc.SAMLMetadata(ctx, "acme"); !errors.Is(err, errDown) {
		t.Errorf("an unreadable key = %v", err)
	}
	w.st.fail = "Providers"
	if _, err := w.svc.SAMLMetadata(ctx, "acme"); !errors.Is(err, errDown) {
		t.Errorf("a store that is down = %v", err)
	}
}

func TestUnitSAMLIdentity(t *testing.T) {
	persistent := sso.Settings{NameIDFormat: sso.NameIDPersistent}
	mapped := sso.Settings{NameIDFormat: sso.NameIDTransient, ClaimMapping: []sso.ClaimMappingEntry{
		{Name: "subject", Value: "uid"},
		{Name: "login", Value: "username"},
		{Name: "name", Value: "displayName"},
		{Name: "email", Value: "mail"},
		{Name: "groups", Value: "memberOf"},
	}}
	for name, c := range map[string]struct {
		s    sso.Settings
		a    sso.Assertion
		want sso.Identity
		err  error
	}{
		"persistent": {
			s: persistent, a: sso.Assertion{
				NameID: "p-1", NameIDFormat: sso.NameIDPersistentURI, SessionIndex: "s",
				Attributes: map[string][]string{"Teams": {"a", "", "b"}},
			},
			want: sso.Identity{Subject: "p-1", Login: "p-1", Name: "p-1", Groups: []string{"a", "b"}, SID: "s"},
		},
		"mapped": {
			s: mapped, a: sso.Assertion{NameID: "t-1", NameIDFormat: sso.NameIDTransientURI, Attributes: map[string][]string{
				"uid": {"", "u-1"}, "username": {"alice"}, "displayName": {"Alice"}, "mail": {"a@x.test"},
				"memberOf": {"ops"}, "Teams": {"ignored"},
			}},
			want: sso.Identity{Subject: "u-1", Login: "alice", Name: "Alice", Email: "a@x.test", Groups: []string{"ops"}},
		},
		"email NameID": {
			s:    sso.Settings{NameIDFormat: sso.NameIDEmail, ClaimMapping: []sso.ClaimMappingEntry{{Name: "subject", Value: "uid"}}},
			a:    sso.Assertion{NameID: "a@x.test", NameIDFormat: sso.NameIDEmailURI, Attributes: map[string][]string{"uid": {"u-1"}}},
			want: sso.Identity{Subject: "u-1", Login: "u-1", Name: "u-1", Email: "a@x.test", Groups: []string{}},
		},
		"mapped subject missing": {
			s: mapped, a: sso.Assertion{NameID: "t-1", NameIDFormat: sso.NameIDTransientURI}, err: sso.ErrToken,
		},
		"transient without a mapping": {
			s: sso.Settings{NameIDFormat: sso.NameIDTransient}, a: sso.Assertion{NameID: "t-1", NameIDFormat: sso.NameIDTransientURI},
			err: sso.ErrToken,
		},
		"persistent asked, transient answered": {
			s: persistent, a: sso.Assertion{NameID: "t-1", NameIDFormat: sso.NameIDTransientURI}, err: sso.ErrToken,
		},
		"persistent without a NameID": {
			s: persistent, a: sso.Assertion{NameIDFormat: sso.NameIDPersistentURI}, err: sso.ErrToken,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := c.s.SAMLIdentity(c.a)
			if !errors.Is(err, c.err) {
				t.Fatalf("SAMLIdentity = %v, want %v", err, c.err)
			}
			if diff := cmp.Diff(c.want, got); c.err == nil && diff != "" {
				t.Errorf("(-want +got):\n%s", diff)
			}
		})
	}
	for f, uri := range map[sso.NameIDFormat]string{
		sso.NameIDPersistent: sso.NameIDPersistentURI, sso.NameIDEmail: sso.NameIDEmailURI,
		sso.NameIDTransient: sso.NameIDTransientURI, "": sso.NameIDTransientURI,
	} {
		if f.URI() != uri {
			t.Errorf("%q.URI() = %q", f, f.URI())
		}
	}
}

func samlInput() sso.SAMLInput {
	return sso.SAMLInput{Metadata: "https://adfs.test/metadata", Dynamic: true, NameIDFormat: ptr("PERSISTENT")}
}

// TestUnitSAMLSettingsLifecycle creates the default SAML provider through
// the SSO tag, disabled, with a signing key, named after its identity
// provider, reads it, replaces its claim mapping, and deletes it, dropping
// its sessions.
func TestUnitSAMLSettingsLifecycle(t *testing.T) {
	w := newWorld(nil)
	ctx := t.Context()
	if _, err := w.s.SAMLSettings(ctx, w.admin); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("no settings = %v", err)
	}
	p, err := w.s.CreateSAML(ctx, w.admin, samlInput())
	if err != nil || !p.Default || p.Enabled() || p.Name != "adfs.test" || p.Kind != sso.SAML ||
		p.Settings.IDPMetadataURL != "https://adfs.test/metadata" || p.Settings.NameIDFormat != sso.NameIDPersistent {
		t.Fatalf("CreateSAML = %+v, %v", p, err)
	}
	if len(w.st.secrets[p.ID]) < 1000 {
		t.Errorf("signing key of %d bytes", len(w.st.secrets[p.ID]))
	}
	if got, err := w.s.SAMLSettings(ctx, w.admin); err != nil || got.ID != p.ID {
		t.Errorf("SAMLSettings = %+v, %v", got, err)
	}
	if _, err := w.s.CreateSAML(ctx, w.admin, samlInput()); !errors.Is(err, sso.ErrDefaultExists) {
		t.Errorf("a second = %v", err)
	}
	got, err := w.s.UpdateSAML(ctx, w.admin, []sso.ClaimMappingEntry{{Name: "groups", Value: "memberOf"}})
	if err != nil || !cmp.Equal(got.Settings.ClaimMapping, []sso.ClaimMappingEntry{{Name: "groups", Value: "memberOf"}}) {
		t.Fatalf("UpdateSAML = %+v, %v", got, err)
	}
	if _, err := w.s.UpdateSAML(ctx, w.admin, []sso.ClaimMappingEntry{{Name: "nope", Value: "x"}}); !errors.Is(err, organization.ErrInvalid) {
		t.Errorf("an invalid mapping = %v", err)
	}
	gone, err := w.s.DeleteSAML(ctx, w.admin)
	if err != nil || gone.ID != p.ID {
		t.Errorf("DeleteSAML = %+v, %v", gone, err)
	}
	if _, err := w.s.DeleteSAML(ctx, w.admin); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("DeleteSAML again = %v", err)
	}
	if _, err := w.s.UpdateSAML(ctx, w.admin, nil); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("UpdateSAML without one = %v", err)
	}
	static := sso.SAMLInput{Metadata: metadata, ClaimMapping: []sso.ClaimMappingEntry{{Name: "subject", Value: "uid"}}}
	w.saml.entity[metadata] = "urn:example:idp"
	if p, err := w.s.CreateSAML(ctx, w.admin, static); err != nil || p.Name != "urn:example:idp" ||
		p.Settings.NameIDFormat != sso.NameIDTransient || p.Settings.IDPMetadata != metadata {
		t.Errorf("static metadata = %+v, %v", p, err)
	}
}

func TestUnitCreateSAMLRefusals(t *testing.T) {
	ctx := t.Context()
	for name, c := range map[string]struct {
		in     sso.SAMLInput
		change func(*world)
		field  string
		want   error
	}{
		"plain http": {in: sso.SAMLInput{Metadata: "http://adfs.test/metadata", Dynamic: true, NameIDFormat: ptr("PERSISTENT")}, field: "metadata"},
		"empty":      {in: sso.SAMLInput{NameIDFormat: ptr("PERSISTENT")}, field: "metadata"},
		"transient without a subject": {
			in: sso.SAMLInput{Metadata: "https://adfs.test/metadata", Dynamic: true}, field: "claimMapping",
		},
		"refused metadata": {
			in: samlInput(), change: func(w *world) { w.saml.entityErr = fmt.Errorf("%w: an aggregate", sso.ErrMetadata) },
			field: "metadata",
		},
		"unreachable": {
			in: samlInput(), change: func(w *world) { w.saml.entityErr = fmt.Errorf("%w: refused", sso.ErrProvider) },
			want: sso.ErrProvider,
		},
		"forbidden":  {in: samlInput(), change: func(w *world) { w.admin = w.member }, want: orgadmin.ErrForbidden},
		"store down": {in: samlInput(), change: func(w *world) { w.st.fail = true }, want: errDown},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(nil)
			if c.change != nil {
				c.change(w)
			}
			_, err := w.s.CreateSAML(ctx, w.admin, c.in)
			if c.field != "" {
				fe, ok := errors.AsType[*organization.FieldError](err)
				if !ok || fe.Field != c.field {
					t.Fatalf("CreateSAML = %v, want a FieldError on %s", err, c.field)
				}
			} else if !errors.Is(err, c.want) {
				t.Fatalf("CreateSAML = %v, want %v", err, c.want)
			}
			if len(w.st.ps) != 0 {
				t.Errorf("a refused create stored %+v", w.st.ps)
			}
		})
	}
}
