package mfa

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"slices"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
	"github.com/go-webauthn/webauthn/protocol/webauthncose"
	"github.com/go-webauthn/webauthn/webauthn"
)

// Algorithms are the COSE algorithms a security key's credential may use:
// EdDSA, ES256 and RS256, each allowed by the FIPS 140-3 module. RS1 hashes
// with SHA-1, which the module refuses.
//
// ref: decision 0006 § "Human login"; decision 0013 § "FIPS 140-3"
var Algorithms = []webauthncose.COSEAlgorithmIdentifier{
	webauthncose.AlgEdDSA, webauthncose.AlgES256, webauthncose.AlgRS256,
}

// Formats are the attestation statement formats a registration may carry.
// The library verifies others, such as tpm, whose statements may name
// their own algorithms, so they are refused before it sees them.
var Formats = []string{"none", "packed", "fido-u2f"}

var (
	// ErrAttestation refuses a registration whose attestation names a
	// format other than Formats or an algorithm other than Algorithms;
	// the error names which.
	ErrAttestation = errors.New("attestation refused")
	// ErrCeremony refuses a registration or an assertion the relying
	// party cannot verify: its challenge, origin, relying party, flags or
	// signature.
	ErrCeremony = errors.New("security key ceremony refused")
	// ErrClone refuses an assertion whose signature counter does not
	// exceed the one the key last carried, the sign of a cloned
	// authenticator.
	ErrClone = errors.New("security key signature counter did not increase")
	// ErrPublicURL refuses a public URL with no https or http origin to be
	// the relying party of.
	ErrPublicURL = errors.New("the public URL has no origin")
	// ErrNoRelyingParty is a server without security keys: its public URL
	// is unset, or its host is an IP address. WebAuthn names a relying
	// party only by a domain name, and browsers refuse a ceremony from an
	// IP origin, so no key can be registered or asserted with there.
	ErrNoRelyingParty = errors.New("security keys need a public URL whose host is a domain name")
)

// RelyingParty speaks WebAuthn for the public URL: its host is the relying
// party ID and the public URL's origin the one origin a ceremony may come
// from. It asks for no attestation and accepts only Algorithms.
type RelyingParty struct{ w *webauthn.WebAuthn }

// NewRelyingParty returns the relying party of publicURL, named name to
// the authenticator. A public URL without an https or http origin is
// ErrPublicURL, and one whose host is an IP address ErrNoRelyingParty.
func NewRelyingParty(publicURL, name string) (*RelyingParty, error) {
	u, err := url.Parse(publicURL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("mfa: %w: %q", ErrPublicURL, publicURL)
	}
	if net.ParseIP(u.Hostname()) != nil {
		return nil, fmt.Errorf("mfa: %w: %q", ErrNoRelyingParty, publicURL)
	}
	w, err := webauthn.New(&webauthn.Config{
		RPID:                  u.Hostname(),
		RPDisplayName:         name,
		RPOrigins:             []string{u.Scheme + "://" + u.Host},
		AttestationPreference: protocol.PreferNoAttestation,
	})
	if err != nil {
		return nil, fmt.Errorf("mfa: relying party: %w", err)
	}
	return &RelyingParty{w: w}, nil
}

// user is a member as the library sees it, with its keys as credentials.
type user struct {
	m    Member
	keys []Key
}

func (u user) WebAuthnID() []byte          { return u.m.ID.ULID[:] }
func (u user) WebAuthnName() string        { return u.m.Login }
func (u user) WebAuthnDisplayName() string { return u.m.Name }
func (u user) WebAuthnCredentials() []webauthn.Credential {
	out := make([]webauthn.Credential, 0, len(u.keys))
	for _, k := range u.keys {
		out = append(out, k.credential())
	}
	return out
}

// credential is k as the library's credential record.
func (k Key) credential() webauthn.Credential {
	return webauthn.Credential{
		ID:            k.CredentialID,
		PublicKey:     k.PublicKey,
		Flags:         webauthn.CredentialFlags{BackupEligible: k.BackupEligible},
		Authenticator: webauthn.Authenticator{SignCount: k.SignCount},
	}
}

// BeginRegistration answers the creation options of a new key of m, which
// excludes its keys, and the challenge its finish is verified against.
func (rp *RelyingParty) BeginRegistration(m Member, keys []Key) (json.RawMessage, string, error) {
	u := user{m: m, keys: keys}
	creation, sd, err := rp.w.BeginRegistration(u,
		webauthn.WithCredentialParameters(webauthn.CredentialParametersRecommendedL3()),
		webauthn.WithConveyancePreference(protocol.PreferNoAttestation),
		webauthn.WithExclusions(webauthn.Credentials(u.WebAuthnCredentials()).CredentialDescriptors()),
	)
	if err != nil {
		return nil, "", fmt.Errorf("mfa: begin registration: %w", err)
	}
	return options(creation, sd.Challenge)
}

// FinishRegistration verifies raw, the credential the browser created for
// challenge, for m, and answers the key it registers: unnamed and without
// IDs. An attestation of a format or algorithm the relying party refuses
// is ErrAttestation, checked before the library verifies anything.
func (rp *RelyingParty) FinishRegistration(m Member, keys []Key, challenge string, raw []byte) (Key, error) {
	parsed, err := protocol.ParseCredentialCreationResponseBytes(raw)
	if err != nil {
		return Key{}, fmt.Errorf("%w: %w", ErrCeremony, err)
	}
	if err := CheckAttestation(parsed.Response.AttestationObject); err != nil {
		return Key{}, err
	}
	cred, err := rp.w.CreateCredential(user{m: m, keys: keys}, rp.session(m, challenge, nil), parsed)
	if err != nil {
		return Key{}, fmt.Errorf("%w: %w", ErrCeremony, err)
	}
	return Key{
		CredentialID: cred.ID, PublicKey: cred.PublicKey,
		SignCount: cred.Authenticator.SignCount, BackupEligible: cred.Flags.BackupEligible,
	}, nil
}

// CheckAttestation refuses an attestation whose format is not one of
// Formats, whose statement names an algorithm that is not one of
// Algorithms, or whose credential's public key is of such an algorithm.
func CheckAttestation(a protocol.AttestationObject) error {
	if !slices.Contains(Formats, a.Format) {
		return fmt.Errorf("%w: the attestation format %q", ErrAttestation, a.Format)
	}
	if v, ok := a.AttStatement["alg"]; ok {
		if alg, ok := coseAlgorithm(v); !ok || !slices.Contains(Algorithms, alg) {
			return fmt.Errorf("%w: the attestation algorithm %v", ErrAttestation, v)
		}
	}
	var pk webauthncose.PublicKeyData
	if err := webauthncbor.Unmarshal(a.AuthData.AttData.CredentialPublicKey, &pk); err != nil {
		return fmt.Errorf("%w: the credential public key: %w", ErrAttestation, err)
	}
	if !slices.Contains(Algorithms, webauthncose.COSEAlgorithmIdentifier(pk.Algorithm)) {
		return fmt.Errorf("%w: the credential algorithm %d", ErrAttestation, pk.Algorithm)
	}
	return nil
}

// coseAlgorithm reads a COSE algorithm as CBOR decodes an integer.
func coseAlgorithm(v any) (webauthncose.COSEAlgorithmIdentifier, bool) {
	switch n := v.(type) {
	case int64:
		return webauthncose.COSEAlgorithmIdentifier(n), true
	case uint64:
		if n <= 1<<31 {
			return webauthncose.COSEAlgorithmIdentifier(n), true
		}
	}
	return 0, false
}

// BeginAssertion answers the request options of an assertion by one of
// m's keys, and the challenge its finish is verified against.
func (rp *RelyingParty) BeginAssertion(m Member, keys []Key) (json.RawMessage, string, error) {
	assertion, sd, err := rp.w.BeginLogin(user{m: m, keys: keys})
	if err != nil {
		return nil, "", fmt.Errorf("mfa: begin assertion: %w", err)
	}
	return options(assertion, sd.Challenge)
}

// FinishAssertion verifies raw, the assertion the browser made for
// challenge by one of m's keys, and answers the key it was made by with
// the signature counter it carried. A counter that does not exceed the
// key's, unless both are 0, is ErrClone.
func (rp *RelyingParty) FinishAssertion(m Member, keys []Key, challenge string, raw []byte) (Key, error) {
	parsed, err := protocol.ParseCredentialRequestResponseBytes(raw)
	if err != nil {
		return Key{}, fmt.Errorf("%w: %w", ErrCeremony, err)
	}
	u := user{m: m, keys: keys}
	var allowed [][]byte
	for _, k := range keys {
		allowed = append(allowed, k.CredentialID)
	}
	cred, err := rp.w.ValidateLogin(u, rp.session(m, challenge, allowed), parsed)
	if err != nil {
		return Key{}, fmt.Errorf("%w: %w", ErrCeremony, err)
	}
	if cred.Authenticator.CloneWarning {
		return Key{}, ErrClone
	}
	for _, k := range keys {
		if bytes.Equal(k.CredentialID, cred.ID) {
			k.SignCount = cred.Authenticator.SignCount
			return k, nil
		}
	}
	return Key{}, fmt.Errorf("%w: no key of the member made it", ErrCeremony)
}

// session is the library's ceremony state of challenge for m, rebuilt from
// what a challenge row keeps: the begin requested no extension, so none is
// lost, and allowed are the member's keys, which the begin allowed.
func (rp *RelyingParty) session(m Member, challenge string, allowed [][]byte) webauthn.SessionData {
	return webauthn.SessionData{
		Challenge:            challenge,
		RelyingPartyID:       rp.w.Config.RPID,
		UserID:               user{m: m}.WebAuthnID(),
		AllowedCredentialIDs: allowed,
		UserVerification:     protocol.VerificationPreferred,
		CredParams:           webauthn.CredentialParametersRecommendedL3(),
	}
}

// options is v, a ceremony's options, as JSON, and its challenge.
func options(v any, challenge string) (json.RawMessage, string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, "", fmt.Errorf("mfa: encode options: %w", err)
	}
	return b, challenge, nil
}
