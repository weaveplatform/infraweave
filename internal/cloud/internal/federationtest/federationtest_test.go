package federationtest_test

import (
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/cloud/internal/federationtest"
)

func TestUnitVerify(t *testing.T) {
	is := federationtest.NewIssuer()
	t.Cleanup(is.Close)
	v := federationtest.NewVerifier()
	v.SetClient(&http.Client{Timeout: 10 * time.Second})
	raw := is.Sign(is.Token(map[string]any{"sub": "space:legacy", "aud": "infraweave.test/acme", "scope": "read"}))
	c, err := v.Verify(t.Context(), is.URL, raw)
	if err != nil {
		t.Fatal(err)
	}
	if c.String("sub") != "space:legacy" || c.String("scope") != "read" || c.String("nope") != "" ||
		!reflect.DeepEqual(c.Audiences(), []string{"infraweave.test/acme"}) ||
		!c.Contains([]string{"x", "infraweave.test/acme"}) || c.Contains([]string{"x"}) ||
		time.Until(c.Expiry()) < 50*time.Minute {
		t.Fatalf("claims = %v", c)
	}
	// The issuer's provider is kept for its next token, an aud list.
	if _, err := v.Verify(t.Context(), is.URL, is.Sign(is.Token(map[string]any{"aud": []string{"a", "b"}}))); err != nil {
		t.Fatal(err)
	}
}

func TestUnitAudiences(t *testing.T) {
	for _, c := range []struct {
		aud  any
		want []string
	}{
		{"one", []string{"one"}},
		{[]any{"one", 2, "three"}, []string{"one", "three"}},
		{nil, nil},
	} {
		if got := (federationtest.Claims{"aud": c.aud}).Audiences(); !reflect.DeepEqual(got, c.want) {
			t.Errorf("Audiences(%v) = %v, want %v", c.aud, got, c.want)
		}
	}
	if !(federationtest.Claims{}).Expiry().IsZero() {
		t.Error("a token without exp has an expiry")
	}
}

func TestUnitRefusals(t *testing.T) {
	is := federationtest.NewIssuer()
	t.Cleanup(is.Close)
	other := federationtest.NewIssuer()
	t.Cleanup(other.Close)
	v := federationtest.NewVerifier()
	good := is.Sign(is.Token(map[string]any{"sub": "s"}))
	for _, c := range []struct {
		name, issuer, raw string
		want              error
	}{
		{"not a JWS", is.URL, "a.b", federationtest.ErrMalformed},
		{"payload not base64", is.URL, "a.!!.c", federationtest.ErrMalformed},
		{"payload not an object", is.URL, "a.bnVsbA.c", federationtest.ErrMalformed},
		{"another key", is.URL, federationtest.SignWith(federationtest.NewKey(), is.Token(nil)), federationtest.ErrUnverified},
		{"another issuer", other.URL, good, federationtest.ErrUnverified},
		{"expired", is.URL, is.Sign(is.Token(map[string]any{"exp": time.Now().Add(-time.Minute).Unix()})), federationtest.ErrExpired},
		{"not yet valid", is.URL, is.Sign(is.Token(map[string]any{"nbf": time.Now().Add(time.Hour).Unix()})), federationtest.ErrUnverified},
		{"undiscoverable", "http://127.0.0.1:1", good, federationtest.ErrUnknown},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := v.Verify(t.Context(), c.issuer, c.raw)
			if !errors.Is(err, c.want) {
				t.Fatalf("Verify = %v, want %v", err, c.want)
			}
			if strings.Contains(err.Error(), c.raw) {
				t.Fatal("the error holds the token")
			}
		})
	}
}

func TestUnitClock(t *testing.T) {
	is := federationtest.NewIssuer()
	t.Cleanup(is.Close)
	v := federationtest.NewVerifier()
	raw := is.Sign(is.Token(nil))
	ahead := time.Now().Add(2 * time.Hour)
	v.SetClock(func() time.Time { return ahead })
	if !v.Now().Equal(ahead) {
		t.Fatal("the clock is not the verifier's")
	}
	if _, err := v.Verify(t.Context(), is.URL, raw); !errors.Is(err, federationtest.ErrExpired) {
		t.Fatalf("Verify two hours on = %v", err)
	}
}

func TestUnitUnverified(t *testing.T) {
	is := federationtest.NewIssuer()
	t.Cleanup(is.Close)
	c, err := federationtest.Unverified(federationtest.SignWith(federationtest.NewKey(), map[string]any{"runId": "r"}))
	if err != nil || c.String("runId") != "r" {
		t.Fatalf("Unverified = %v, %v", c, err)
	}
}
