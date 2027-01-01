package audit

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

func TestUnitActorFormat(t *testing.T) {
	run := kernel.NewULID()
	for _, tc := range []struct {
		p    kernel.Principal
		want kernel.AuditActor
	}{
		{kernel.Principal{Kind: kernel.PrincipalUser, Source: "github", Identity: "octo"}, kernel.AuditActor{Username: "github::octo"}},
		{kernel.Principal{Kind: kernel.PrincipalChat, Source: "slack", Identity: "U1"}, kernel.AuditActor{Username: "slack::U1"}},
		{kernel.Principal{Kind: kernel.PrincipalRun, ActorID: run}, kernel.AuditActor{Username: "infraweave", Run: run}},
		{kernel.Principal{Kind: kernel.PrincipalWorker, ActorID: run, Login: "worker"}, kernel.AuditActor{}},
		{kernel.Principal{Kind: kernel.PrincipalRunner, ActorID: run}, kernel.AuditActor{}},
		{kernel.Principal{Kind: kernel.PrincipalAnonymous}, kernel.AuditActor{}},
	} {
		if got := ActorOf(tc.p); got != tc.want {
			t.Errorf("the actor of a %s is %+v, want %+v", tc.p.Kind, got, tc.want)
		}
	}

	e := kernel.AuditEntry{
		AccountID: kernel.NewULID(), Action: StackCreate, EventType: "CREATE",
		AffectedResource: kernel.AuditResource{Type: "STACK", ID: "infra"},
	}
	for username, ok := range map[string]bool{
		"infraweave": true, "github::octo": true, "oidc::https://idp::x": true,
		"": false, "alice": false, "::octo": false, "github::": false, "Infraweave": false,
	} {
		e.Actor.Username = username
		if err := validate(e); (err == nil) != ok || err != nil && !errors.Is(err, ErrEntry) {
			t.Errorf("an entry by %q: %v, accepted: %t", username, err, ok)
		}
	}
}

func TestUnitSecretFieldsAreHashed(t *testing.T) {
	t.Cleanup(func() { secretKey.Store(nil) })
	secretKey.Store(nil)
	hashed := func(action, body string) string {
		t.Helper()
		out, err := sanitize(action, json.RawMessage(body))
		if err != nil {
			t.Fatal(err)
		}
		return string(out)
	}
	hook := `{"name":"Hook","secret":"s3cret","retries":12345678901234567890}`
	if _, err := sanitize(NamedWebhookCreate, json.RawMessage(hook)); !errors.Is(err, ErrSecretKey) {
		t.Fatalf("a secret without a key: %v", err)
	}
	if got := hashed(NamedWebhookCreate, `{"name":"Hook","secret":null}`); got != `{"name":"Hook","secret":null}` {
		t.Errorf("a body without a secret became %s", got)
	}

	// echo -n s3cret | openssl dgst -sha256 -hmac (one, 16 times)
	const one = "3d9880eb1044b267969a0c08fe4b7d2e27670bbd3e528ee880965d39cfdc4f04"
	SetSecretKey(bytes.Repeat([]byte("one"), 16))
	if got, want := hashed(NamedWebhookCreate, hook),
		`{"name":"Hook","retries":12345678901234567890,"secret":{"SecretSHA":"`+one+`"}}`; got != want {
		t.Errorf("sanitized to %s, want %s", got, want)
	}
	element := `[{"id":"A","value":"s3cret","writeOnly":true},{"id":"B","value":"plain","writeOnly":false},{"id":"C","value":"plain"}]`
	got := hashed(ContextCreate, `{"configAttachments":`+element+`}`)
	if !strings.Contains(got, `{"id":"A","value":{"SecretSHA":"`+one+`"},"writeOnly":true}`) ||
		!strings.Contains(got, `{"id":"B","value":"plain","writeOnly":false},{"id":"C","value":"plain"}`) {
		t.Errorf("configuration elements sanitized to %s", got)
	}

	SetSecretKey(bytes.Repeat([]byte("two"), 16))
	if got := hashed(NamedWebhookCreate, hook); strings.Contains(got, one) || strings.Contains(got, "s3cret") {
		t.Errorf("under another key: %s", got)
	}
	if _, err := sanitize(NamedWebhookCreate, json.RawMessage(`{`)); !errors.Is(err, ErrEntry) {
		t.Errorf("a body that is no JSON: %v", err)
	}
}
