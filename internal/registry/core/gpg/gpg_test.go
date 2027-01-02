package gpg_test

import (
	"bytes"
	"crypto/fips140"
	"errors"
	"io"
	"slices"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/internal/registry/core/gpg"
)

// fixture is a public key in testdata, exported with gpg --armor --export.
func fixture(t *testing.T, name string) string {
	t.Helper()
	b, err := repofiles.Read(t, "internal/registry/core/gpg/testdata/"+name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestUnitGPGKeyIdentity reads each fixture as GnuPG lists it: the IDs
// are copied from the .colons file beside it, gpg --show-keys
// --with-colons, field 5 of the pub line and of each sub line whose
// capabilities, field 12, hold s.
func TestUnitGPGKeyIdentity(t *testing.T) {
	for _, tc := range []struct {
		file    string
		id      string
		signing []string
	}{
		{file: "primary-signs.asc", id: "541EC2D1D961DF30"},
		{file: "subkey-signs.asc", id: "B50361E549F7E95C", signing: []string{"DA6C33A10C7B8D0F"}},
	} {
		t.Run(tc.file, func(t *testing.T) {
			armor := fixture(t, tc.file)
			k, err := gpg.Parse(armor)
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if k.ID != tc.id {
				t.Errorf("ID = %q, want %q", k.ID, tc.id)
			}
			if !slices.Equal(k.SigningSubkeyIDs, tc.signing) {
				t.Errorf("SigningSubkeyIDs = %q, want %q", k.SigningSubkeyIDs, tc.signing)
			}
			if k.Armor != armor {
				t.Error("Armor is not the armour as given")
			}
		})
	}
}

// generated is a new key's public and private blocks, each armoured.
func generated(t *testing.T) (public, private string) {
	t.Helper()
	var (
		e   *openpgp.Entity
		err error
	)
	// A version 4 key's fingerprint is its SHA-1, which fips140=only
	// refuses, as it refuses every SHA-1.
	fips140.WithoutEnforcement(func() {
		e, err = openpgp.NewEntity("Generated", "", "", &packet.Config{
			Algorithm: packet.PubKeyAlgoRSA, RSABits: 2048,
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	block := func(kind string, write func(io.Writer) error) string {
		var b bytes.Buffer
		w, err := armor.Encode(&b, kind, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := write(w); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	public = block(openpgp.PublicKeyType, e.Serialize)
	private = block(openpgp.PrivateKeyType, func(w io.Writer) error { return e.SerializePrivate(w, nil) })
	return public, private
}

// TestUnitGPGKeyRejectsPrivateKey refuses secret key material, which
// Spacelift registers (observed 2026-12-19) and infraweave never keeps,
// and answers text that is no key with the words Spacelift answered.
func TestUnitGPGKeyRejectsPrivateKey(t *testing.T) {
	public, private := generated(t)
	for _, tc := range []struct {
		name  string
		armor string
		want  error
	}{
		{name: "a private key block", armor: private, want: gpg.ErrPrivateKey},
		{name: "a public block then a private block", armor: public + "\n" + private, want: gpg.ErrPrivateKey},
		{name: "text that is no armour", armor: "not a key", want: gpg.ErrNotAKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := gpg.Parse(tc.armor)
			if !errors.Is(err, tc.want) {
				t.Fatalf("Parse = %v, want %v", err, tc.want)
			}
		})
	}
	_, err := gpg.Parse("not a key")
	const want = "could not parse the key: openpgp: invalid argument: no armored data found"
	if err == nil || err.Error() != want {
		t.Errorf("Parse(not a key) = %v, want %q", err, want)
	}

	// Spacelift registers the first of two public keys in one armoured
	// block and ignores the second (observed 2026-12-21). The IDs are
	// GnuPG's pub lines of the fixture, in its order.
	k, err := gpg.Parse(fixture(t, "two-keys.asc"))
	if err != nil || k.ID != "D1970D6B0941D4BF" {
		t.Errorf("Parse(two keys) = %q, %v, want the first key D1970D6B0941D4BF", k.ID, err)
	}
	if k, err := gpg.Parse(fixture(t, "second-of-two.asc")); err != nil || k.ID != "F4C78E740BB9E80D" {
		t.Errorf("Parse(the second key alone) = %q, %v, want F4C78E740BB9E80D", k.ID, err)
	}
}
