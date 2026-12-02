package mfa_test

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/descope/virtualwebauthn"
	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/mfa"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// publicURL is the relying party's public URL, whose host is its ID.
const publicURL = "https://iw.test"

// browser is the relying party as the virtual authenticator's browser
// sees it.
var browser = virtualwebauthn.RelyingParty{ID: "iw.test", Name: "infraweave", Origin: publicURL}

func newParty(t *testing.T) *mfa.RelyingParty {
	t.Helper()
	rp, err := mfa.NewRelyingParty(publicURL+"/console", "infraweave")
	if err != nil {
		t.Fatal(err)
	}
	return rp
}

// attest is the attestation the authenticator makes of cred for opts, a
// registration's creation options.
func attest(t *testing.T, auth virtualwebauthn.Authenticator, cred virtualwebauthn.Credential, opts json.RawMessage) []byte {
	t.Helper()
	o, err := virtualwebauthn.ParseAttestationOptions(string(opts))
	if err != nil {
		t.Fatal(err)
	}
	return []byte(virtualwebauthn.CreateAttestationResponse(browser, auth, cred, *o))
}

// assert is the assertion the authenticator makes with cred for opts, an
// assertion's request options.
func assert(t *testing.T, auth virtualwebauthn.Authenticator, cred virtualwebauthn.Credential, opts json.RawMessage) []byte {
	t.Helper()
	o, err := virtualwebauthn.ParseAssertionOptions(string(opts))
	if err != nil {
		t.Fatal(err)
	}
	return []byte(virtualwebauthn.CreateAssertionResponse(browser, auth, cred, *o))
}

// rewrite is the attestation raw with its attestation object changed by
// change.
func rewrite(t *testing.T, raw []byte, change func(map[string]any)) []byte {
	t.Helper()
	var v map[string]any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	resp := v["response"].(map[string]any)
	b, err := base64.RawURLEncoding.DecodeString(resp["attestationObject"].(string))
	if err != nil {
		t.Fatal(err)
	}
	var obj map[string]any
	if err := webauthncbor.Unmarshal(b, &obj); err != nil {
		t.Fatal(err)
	}
	change(obj)
	if b, err = webauthncbor.Marshal(obj); err != nil {
		t.Fatal(err)
	}
	resp["attestationObject"] = base64.RawURLEncoding.EncodeToString(b)
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// TestUnitRelyingParty registers a P-256 and an RSA-2048 key and asserts
// with each, both allowed by the FIPS 140-3 module, and refuses an
// assertion whose counter does not increase.
func TestUnitRelyingParty(t *testing.T) {
	rp := newParty(t)
	m := mfa.Member{ID: kernel.NewMemberID(), Login: "alice", Name: "Alice"}
	for _, kt := range []virtualwebauthn.KeyType{virtualwebauthn.KeyTypeEC2, virtualwebauthn.KeyTypeRSA} {
		t.Run(string(kt), func(t *testing.T) {
			auth := virtualwebauthn.NewAuthenticator()
			cred := virtualwebauthn.NewCredential(kt)
			opts, challenge, err := rp.BeginRegistration(m, nil)
			if err != nil {
				t.Fatal(err)
			}
			var creation protocol.CredentialCreation
			if err := json.Unmarshal(opts, &creation); err != nil {
				t.Fatal(err)
			}
			pk := creation.Response
			algs := make([]webauthncose.COSEAlgorithmIdentifier, 0, len(pk.Parameters))
			for _, p := range pk.Parameters {
				algs = append(algs, p.Algorithm)
			}
			if pk.RelyingParty.ID != "iw.test" || pk.Attestation != protocol.PreferNoAttestation ||
				pk.User.ID != base64.RawURLEncoding.EncodeToString(m.ID.ULID[:]) || pk.User.Name != "alice" ||
				!slices.Equal(algs, mfa.Algorithms) || challenge != pk.Challenge.String() {
				t.Errorf("creation options %+v, challenge %q", pk, challenge)
			}
			k, err := rp.FinishRegistration(m, nil, challenge, attest(t, auth, cred, opts))
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(k.CredentialID, cred.ID) || len(k.PublicKey) == 0 || k.SignCount != 0 {
				t.Errorf("registered %+v", k)
			}
			keys := []mfa.Key{k}

			opts, _, err = rp.BeginRegistration(m, keys)
			if err != nil {
				t.Fatal(err)
			}
			if o, _ := virtualwebauthn.ParseAttestationOptions(string(opts)); !cred.IsExcludedForAttestation(*o) {
				t.Errorf("a second registration does not exclude the key: %s", opts)
			}

			opts, challenge, err = rp.BeginAssertion(m, keys)
			if err != nil {
				t.Fatal(err)
			}
			if o, _ := virtualwebauthn.ParseAssertionOptions(string(opts)); !cred.IsAllowedForAssertion(*o) {
				t.Errorf("the assertion does not allow the key: %s", opts)
			}
			cred.Counter = 1
			used, err := rp.FinishAssertion(m, keys, challenge, assert(t, auth, cred, opts))
			if err != nil || used.SignCount != 1 || !slices.Equal(used.CredentialID, cred.ID) {
				t.Fatalf("asserted %+v, %v", used, err)
			}
			keys[0].SignCount = used.SignCount

			opts, challenge, _ = rp.BeginAssertion(m, keys)
			if _, err := rp.FinishAssertion(m, keys, challenge, assert(t, auth, cred, opts)); !errors.Is(err, mfa.ErrClone) {
				t.Errorf("a counter that did not increase = %v", err)
			}
		})
	}
}

func TestUnitRelyingPartyRefusals(t *testing.T) {
	rp := newParty(t)
	m := mfa.Member{ID: kernel.NewMemberID(), Login: "alice", Name: "Alice"}
	auth := virtualwebauthn.NewAuthenticator()
	cred := virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2)
	opts, challenge, err := rp.BeginRegistration(m, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw := attest(t, auth, cred, opts)
	for name, c := range map[string]struct {
		raw       []byte
		challenge string
		want      error
	}{
		"a tpm attestation": {rewrite(t, raw, func(o map[string]any) { o["fmt"] = "tpm" }), challenge, mfa.ErrAttestation},
		"an RS1 attestation": {rewrite(t, raw, func(o map[string]any) {
			o["attStmt"].(map[any]any)["alg"] = int64(webauthncose.AlgRS1)
		}), challenge, mfa.ErrAttestation},
		"a text algorithm": {rewrite(t, raw, func(o map[string]any) {
			o["attStmt"].(map[any]any)["alg"] = "ES256"
		}), challenge, mfa.ErrAttestation},
		"not a credential":  {[]byte(`{}`), challenge, mfa.ErrCeremony},
		"another challenge": {raw, "other", mfa.ErrCeremony},
		"another origin":    {attestFrom(t, auth, cred, opts, "https://evil.test"), challenge, mfa.ErrCeremony},
	} {
		if _, err := rp.FinishRegistration(m, nil, c.challenge, c.raw); !errors.Is(err, c.want) {
			t.Errorf("%s = %v, want %v", name, err, c.want)
		}
	}

	k, err := rp.FinishRegistration(m, nil, challenge, raw)
	if err != nil {
		t.Fatal(err)
	}
	keys := []mfa.Key{k}
	opts, challenge, _ = rp.BeginAssertion(m, keys)
	cred.Counter = 1
	other := virtualwebauthn.NewCredential(virtualwebauthn.KeyTypeEC2)
	for name, raw := range map[string][]byte{
		"not an assertion":    []byte(`{}`),
		"another key's":       assertWith(t, auth, other, opts),
		"another challenge's": assert(t, auth, cred, mustAssertion(t, rp, m, keys)),
	} {
		if _, err := rp.FinishAssertion(m, keys, challenge, raw); !errors.Is(err, mfa.ErrCeremony) {
			t.Errorf("%s = %v", name, err)
		}
	}
	if _, _, err := rp.BeginAssertion(m, nil); err == nil {
		t.Error("an assertion without a key began")
	}

	for _, u := range []string{"", "iw.test", "ftp://iw.test", "https://"} {
		if _, err := mfa.NewRelyingParty(u, "infraweave"); !errors.Is(err, mfa.ErrPublicURL) {
			t.Errorf("NewRelyingParty(%q) = %v, want ErrPublicURL", u, err)
		}
	}
}

// TestUnitRelyingPartyHost checks that a public URL whose host is an IP
// address has no relying party, as WebAuthn names one only by a domain
// name, and that localhost, a domain name, has one.
func TestUnitRelyingPartyHost(t *testing.T) {
	for _, u := range []string{"http://172.17.0.1:8765", "https://127.0.0.1", "http://[::1]:8080"} {
		if rp, err := mfa.NewRelyingParty(u, "infraweave"); rp != nil || !errors.Is(err, mfa.ErrNoRelyingParty) {
			t.Errorf("NewRelyingParty(%q) = %v, %v, want ErrNoRelyingParty", u, rp, err)
		}
	}
	rp, err := mfa.NewRelyingParty("http://localhost:8080", "infraweave")
	if err != nil {
		t.Fatalf("localhost: %v", err)
	}
	m := mfa.Member{ID: kernel.NewMemberID(), Login: "alice", Name: "Alice"}
	opts, _, err := rp.BeginRegistration(m, nil)
	if err != nil {
		t.Fatal(err)
	}
	var creation protocol.CredentialCreation
	if err := json.Unmarshal(opts, &creation); err != nil || creation.Response.RelyingParty.ID != "localhost" {
		t.Errorf("localhost's relying party = %+v, %v", creation.Response.RelyingParty, err)
	}
}

// attestFrom is attest with the browser at origin.
func attestFrom(t *testing.T, auth virtualwebauthn.Authenticator, cred virtualwebauthn.Credential, opts json.RawMessage, origin string) []byte {
	t.Helper()
	o, err := virtualwebauthn.ParseAttestationOptions(string(opts))
	if err != nil {
		t.Fatal(err)
	}
	rp := browser
	rp.Origin = origin
	return []byte(virtualwebauthn.CreateAttestationResponse(rp, auth, cred, *o))
}

// assertWith is an assertion by cred, which opts need not allow.
func assertWith(t *testing.T, auth virtualwebauthn.Authenticator, cred virtualwebauthn.Credential, opts json.RawMessage) []byte {
	t.Helper()
	return assert(t, auth, cred, opts)
}

// mustAssertion is another assertion's options.
func mustAssertion(t *testing.T, rp *mfa.RelyingParty, m mfa.Member, keys []mfa.Key) json.RawMessage {
	t.Helper()
	opts, _, err := rp.BeginAssertion(m, keys)
	if err != nil {
		t.Fatal(err)
	}
	return opts
}

func TestUnitCheckAttestation(t *testing.T) {
	key := func(alg webauthncose.COSEAlgorithmIdentifier) []byte {
		b, err := webauthncbor.Marshal(map[int]any{1: 2, 3: int64(alg)})
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	obj := func(format string, stmt map[string]any, pk []byte) protocol.AttestationObject {
		var a protocol.AttestationObject
		a.Format, a.AttStatement, a.AuthData.AttData.CredentialPublicKey = format, stmt, pk
		return a
	}
	if err := mfa.CheckAttestation(obj("none", nil, key(webauthncose.AlgES256))); err != nil {
		t.Errorf("none = %v", err)
	}
	if err := mfa.CheckAttestation(obj("packed", map[string]any{"alg": uint64(7)}, key(webauthncose.AlgEdDSA))); err == nil {
		t.Error("a positive algorithm passed")
	}
	if err := mfa.CheckAttestation(obj("packed", map[string]any{"alg": uint64(1) << 40}, key(webauthncose.AlgES256))); err == nil {
		t.Error("an algorithm out of range passed")
	}
	for name, a := range map[string]protocol.AttestationObject{
		"an RS1 key":           obj("none", nil, key(webauthncose.AlgRS1)),
		"an unreadable key":    obj("fido-u2f", nil, []byte{0xff}),
		"an apple attestation": obj("apple", nil, key(webauthncose.AlgES256)),
	} {
		if err := mfa.CheckAttestation(a); !errors.Is(err, mfa.ErrAttestation) {
			t.Errorf("%s = %v", name, err)
		}
	}
}
