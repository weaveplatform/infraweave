package pg_test

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/integration"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// apps is a GitHub host that knows the code "good", reports every App
// OK, and writes a manifest naming its webhook and redirect URLs.
type apps struct{}

func (apps) App(_ context.Context, in port.Integration) port.App {
	return port.App{
		Status: port.AppOK, URL: "https://github.example/apps/" + in.Settings.AppID,
		Installations: []port.Installation{{ID: 7, Account: "acme"}},
	}
}

func (apps) Manifest(host, owner, webhookURL, redirectURL, state string) (port.Manifest, error) {
	return port.Manifest{
		Endpoint: host + "/organizations/" + owner + "/settings/apps/new?state=" + state,
		Manifest: webhookURL + " " + redirectURL,
	}, nil
}

func (apps) Convert(_ context.Context, apiHost, code string) (port.Created, error) {
	if code != "good" {
		return port.Created{}, port.ErrNotFound
	}
	return port.Created{
		Name: "Acme App " + strings.TrimPrefix(apiHost, "https://"), AppID: "42",
		PrivateKey: appKey(), WebhookSecret: []byte("app-secret"),
	}, nil
}

// appKey is the private key of every App apps converts a code into.
var appKey = sync.OnceValue(func() []byte {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return pem.EncodeToMemory(&pem.Block{
		Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k),
	})
})

// TestAccNoApps preserves the manifest failure when no App client is bound.
func TestAccNoApps(t *testing.T) {
	f := newFixture(t)
	bare := f.deps
	bare.Apps = nil
	svc := integration.New(bare)
	if _, err := svc.OpenManifest(t.Context(), f.admin, "", "", "acme"); !errors.Is(err, integration.ErrNotConfigured) {
		t.Errorf("OpenManifest with no App client = %v", err)
	}
	if _, err := svc.FromManifest(t.Context(), f.admin, integration.ManifestInput{Code: "good", State: "state"}); !errors.Is(err, integration.ErrNotConfigured) {
		t.Errorf("FromManifest with no App client = %v", err)
	}
}

// TestAccManifest checks that a manifest form names its webhook and
// redirect URLs, that completing it creates the default GitHub Enterprise
// integration with the form's ID, that the next is not the default, and
// that a completed, unknown, expired or malformed state, an unknown code
// and a host that is not https are refused at their fields.
func TestAccManifest(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	m, err := f.svc.OpenManifest(ctx, f.admin, "", "", "acme")
	if err != nil {
		t.Fatal(err)
	}
	state := m.Endpoint[strings.LastIndex(m.Endpoint, "=")+1:]
	if !strings.HasPrefix(m.Endpoint, "https://github.com/organizations/acme/") ||
		m.Manifest != "https://infraweave.example/webhooks/vcs/github_enterprise/"+state+
			" https://infraweave.example/vcs/github-enterprise/manifest" {
		t.Errorf("manifest = %+v", m)
	}
	in, err := f.svc.FromManifest(ctx, f.admin, integration.ManifestInput{Code: "good", State: state})
	if err != nil || in.ID.String() != state || !in.IsDefault ||
		in.Name != "Acme App api.github.com" || in.Settings.AppID != "42" ||
		in.Settings.UserFacingHost != "https://github.com" {
		t.Fatalf("FromManifest = %+v, %v", in, err)
	}
	d, err := f.svc.Details(ctx, in)
	if err != nil || d.WebhookSecret != "app-secret" || d.App == nil ||
		d.App.URL != "https://github.example/apps/42" ||
		d.WebhookURL != "https://infraweave.example/webhooks/vcs/github_enterprise/"+state {
		t.Errorf("Details = %+v, %v", d, err)
	}
	if _, err := f.svc.FromManifest(ctx, f.admin, integration.ManifestInput{Code: "good", State: state}); !slices.Equal(
		pointers(t, err), []string{"/state"}) {
		t.Errorf("a completed form = %v", err)
	}
	m, err = f.svc.OpenManifest(
		ctx,
		f.admin,
		"https://ghe.example/",
		"https://ghe.example/api/v3",
		"",
	)
	if err != nil {
		t.Fatal(err)
	}
	next := m.Endpoint[strings.LastIndex(m.Endpoint, "=")+1:]
	if _, err := f.svc.FromManifest(ctx, f.admin, integration.ManifestInput{Code: "bad", State: next}); !slices.Equal(
		pointers(t, err), []string{"/code"}) {
		t.Errorf("an unknown code = %v", err)
	}
	m, _ = f.svc.OpenManifest(ctx, f.admin, "https://ghe.example", "https://ghe.example/api/v3", "")
	next = m.Endpoint[strings.LastIndex(m.Endpoint, "=")+1:]
	in, err = f.svc.FromManifest(ctx, f.admin, integration.ManifestInput{Code: "good", State: next})
	if err != nil || in.IsDefault || in.Settings.UserFacingHost != "https://ghe.example" {
		t.Errorf("a second App = %+v, %v", in, err)
	}

	m, _ = f.svc.OpenManifest(ctx, f.admin, "", "", "")
	late := f.deps
	late.Now = func() time.Time { return time.Unix(1_700_000_000, 0).Add(integration.ManifestTTL) }
	expired := m.Endpoint[strings.LastIndex(m.Endpoint, "=")+1:]
	for _, state := range []string{expired, kernel.NewULID().String(), "nope"} {
		if _, err := integration.New(late).FromManifest(ctx, f.admin, integration.ManifestInput{Code: "good", State: state}); !slices.Equal(
			pointers(t, err), []string{"/state"}) {
			t.Errorf("state %s = %v", state, err)
		}
	}
	_, err = f.svc.OpenManifest(ctx, f.admin, "http://github.example", "https://user:pw@x", "")
	if got := pointers(
		t,
		err,
	); !slices.Contains(got, "/host") ||
		!slices.Contains(got, "/apiHost") {
		t.Errorf("hosts that are not https = %v", got)
	}
}

// TestAccAppSettings checks that a create refuses a host that is not
// https, an App ID that is not a number and a private key that is not
// one; that an update keeps the private key when it carries none and
// refuses another space; that a Bitbucket Cloud integration names a bare
// email address and an Azure DevOps one an https organization URL; and that an integration with no App reports none.
func TestAccAppSettings(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	key := appKey()
	in := integration.Input{
		Provider: "GITHUB_ENTERPRISE", Name: "Enterprise", Labels: []string{},
		Settings: port.Settings{
			APIHost: "https://ghe.example", UserFacingHost: "https://ghe.example", AppID: "7",
		},
		Secrets: &integration.Secrets{Credential: key, WebhookSecret: []byte("s")},
	}
	bad := in
	bad.Settings = port.Settings{APIHost: "ftp://ghe", UserFacingHost: "https://", AppID: "x7"}
	bad.Secrets = &integration.Secrets{Credential: []byte("not a key")}
	got := pointers(t, func() error { _, err := f.svc.Create(ctx, f.admin, bad); return err }())
	slices.Sort(got)
	if !slices.Equal(got, []string{"/apiHost", "/appID", "/privateKey", "/userFacingHost"}) {
		t.Errorf("bad settings = %v", got)
	}
	bad.Settings.AppID, bad.Settings.APIHost, bad.Settings.UserFacingHost = "7", "", ""
	if got := pointers(
		t,
		func() error { _, err := f.svc.Create(ctx, f.admin, bad); return err }(),
	); !slices.Equal(
		got,
		[]string{"/privateKey"},
	) {
		t.Errorf("a bad key = %v", got)
	}
	pkcs8 := in
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8.Name = "PKCS8"
	pkcs8.Secrets = &integration.Secrets{
		Credential: pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}),
	}
	if _, err := f.svc.Create(ctx, f.admin, pkcs8); err != nil {
		t.Errorf("a PKCS #8 key = %v", err)
	}

	out, err := f.svc.Create(ctx, f.admin, in)
	if err != nil {
		t.Fatal(err)
	}
	up := in
	up.Space, up.Description = "acme", "renewed"
	up.Secrets = &integration.Secrets{WebhookSecret: []byte("new")}
	if _, err := f.svc.Update(ctx, f.admin, out.ID.String(), kernel.Expect{}, up); err != nil {
		t.Fatal(err)
	}
	sec, err := f.store.Secrets(ctx, f.acct, out.ID)
	if err != nil || string(sec.Credential) != string(key) || string(sec.WebhookSecret) != "new" {
		t.Errorf("secrets after an update with no key = %q, %q, %v",
			sec.Credential, sec.WebhookSecret, err)
	}
	for _, space := range []string{"team", "nowhere"} {
		up.Space = space
		_, err := f.svc.Update(ctx, f.admin, out.ID.String(), kernel.Expect{}, up)
		if !slices.Equal(pointers(t, err), []string{"/customInput/space"}) {
			t.Errorf("an update to space %s = %v", space, err)
		}
	}

	for _, email := range []string{"", "dev", "Dev <dev@acme.example>"} {
		bb := gitlab("Cloud", "", false)
		bb.Provider, bb.Settings = "BITBUCKET_CLOUD", port.Settings{Email: email}
		if got := pointers(
			t,
			func() error { _, err := f.svc.Create(ctx, f.admin, bb); return err }(),
		); !slices.Equal(got, []string{"/email"}) {
			t.Errorf("a Bitbucket Cloud email %q = %v", email, got)
		}
	}

	for _, org := range []string{"", "http://dev.azure.example/acme"} {
		ado := gitlab("Azure", "", false)
		ado.Provider, ado.Settings = "AZURE_DEVOPS", port.Settings{OrganizationURL: org}
		if got := pointers(
			t,
			func() error { _, err := f.svc.Create(ctx, f.admin, ado); return err }(),
		); !slices.Equal(got, []string{"/organizationURL"}) {
			t.Errorf("an Azure DevOps organization URL %q = %v", org, got)
		}
	}

	gl, err := f.svc.Create(ctx, f.admin, gitlab("Lab", "", false))
	if err != nil {
		t.Fatal(err)
	}
	if d, err := f.svc.Details(ctx, gl); err != nil || d.App != nil ||
		d.WebhookURL != "https://infraweave.example/webhooks/vcs/gitlab/"+gl.ID.String() {
		t.Errorf("Details of an integration with no App = %+v, %v", d, err)
	}
}

// TestAccManifestCustomInput checks that a manifest form completed with
// custom fields stores them as a create does, and that fields a create
// refuses leave the form open: its code converts once, so the App would
// be lost with it.
func TestAccManifestCustomInput(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	m, err := f.svc.OpenManifest(ctx, f.admin, "", "", "acme")
	if err != nil {
		t.Fatal(err)
	}
	state := m.Endpoint[strings.LastIndex(m.Endpoint, "=")+1:]
	complete := func(custom integration.Input) (integration.Integration, error) {
		return f.svc.FromManifest(ctx, f.admin, integration.ManifestInput{
			Code: "good", State: state, TriggerRunPerCommit: true, Custom: &custom,
		})
	}
	for name, tt := range map[string]struct {
		custom integration.Input
		field  string
	}{
		"no name":                   {integration.Input{Space: "team", Labels: []string{}}, "/customInput/name"},
		"a default outside the top": {integration.Input{Name: "Ours", Space: "team", IsDefault: true, Labels: []string{}}, "/customInput/isDefault"},
	} {
		if _, err := complete(tt.custom); !slices.Contains(pointers(t, err), tt.field) {
			t.Errorf("%s = %v, want %s refused", name, err, tt.field)
		}
	}
	if _, err := complete(integration.Input{Name: "Ours", Space: "nowhere", Labels: []string{}}); err == nil {
		t.Error("an unknown space was accepted")
	}
	_, err = f.svc.FromManifest(ctx, f.reader, integration.ManifestInput{
		Code: "good", State: state, Custom: &integration.Input{Name: "Ours", Space: "team", Labels: []string{}},
	})
	if denied, ok := errors.AsType[*integration.Denied](err); !ok || denied.Action != accessapi.ActionSpaceAdmin {
		t.Errorf("a space its caller only reads = %v", err)
	}
	in, err := complete(integration.Input{
		Name: "Ours", Space: "team", Description: "The team's App", Labels: []string{"team"},
	})
	if err != nil || in.ID.String() != state || in.Name != "Ours" || in.Space != f.team || in.IsDefault ||
		in.Description != "The team's App" || !slices.Equal(in.Labels, []string{"team"}) ||
		in.Settings.AppID != "42" || !in.Settings.TriggerRunPerCommit {
		t.Fatalf("FromManifest = %+v, %v", in, err)
	}
	if got, err := f.store.Get(ctx, f.acct, in.ID, false); err != nil || !got.Settings.TriggerRunPerCommit || got.Name != "Ours" {
		t.Errorf("stored = %+v, %v", got, err)
	}
	for taken := range 2 {
		m, err := f.svc.OpenManifest(ctx, f.admin, "", "", "acme")
		if err != nil {
			t.Fatal(err)
		}
		state = m.Endpoint[strings.LastIndex(m.Endpoint, "=")+1:]
		_, err = complete(integration.Input{Name: "Default", IsDefault: true, Labels: []string{}})
		if taken == 0 && err != nil || taken == 1 && !slices.Equal(pointers(t, err), []string{"/customInput/isDefault"}) {
			t.Errorf("default %d = %v", taken+1, err)
		}
	}
}
