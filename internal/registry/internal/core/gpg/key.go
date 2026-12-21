package gpg

import (
	"crypto/fips140"
	"errors"
	"fmt"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
)

var (
	// ErrPrivateKey reports armour that holds secret key material, which
	// the registry never keeps: it needs a key's public half alone.
	ErrPrivateKey = errors.New("the armour holds a private key; register the public key alone")
	// ErrNotAKey reports text that holds no public key; it wraps the
	// reader's own error, whose words follow it.
	ErrNotAKey = errors.New("could not parse the key")
)

// Key is a public key as an account registers it: ID, its primary key's
// long key ID, 16 upper-case hexadecimal characters, SigningSubkeyIDs,
// those of its subkeys that may sign, and Armor, the armour as given,
// which a provider's signing_keys serves byte for byte.
type Key struct {
	ID               string
	SigningSubkeyIDs []string
	Armor            string
}

// beginArmor starts every armour block.
const beginArmor = "-----BEGIN PGP "

// Parse reads the one public key armor holds. Each armour block's type is
// read before any key, because the key ring reader reads the first block
// alone and would pass a private block that follows a public one.
func Parse(text string) (Key, error) {
	for rest := text; ; {
		i := strings.Index(rest, beginArmor)
		if i < 0 {
			break
		}
		if b, err := armor.Decode(strings.NewReader(rest[i:])); err == nil && b.Type == openpgp.PrivateKeyType {
			return Key{}, ErrPrivateKey
		}
		rest = rest[i+len(beginArmor):]
	}
	var (
		ring openpgp.EntityList
		err  error
	)
	// A version 4 key's fingerprint, which names it, is its SHA-1, which
	// FIPS 140-only mode refuses; no signature is checked here.
	fips140.WithoutEnforcement(func() {
		ring, err = openpgp.ReadArmoredKeyRing(strings.NewReader(text))
	})
	if err != nil {
		return Key{}, fmt.Errorf("%w: %w", ErrNotAKey, err)
	}
	e := ring[0]
	if e.PrivateKey != nil {
		return Key{}, ErrPrivateKey
	}
	k := Key{ID: e.PrimaryKey.KeyIdString(), Armor: text}
	for _, sub := range e.Subkeys {
		sig := sub.Sig
		if sig == nil || !sig.FlagsValid || !sig.FlagSign || sub.Revoked(sig.CreationTime) {
			continue
		}
		k.SigningSubkeyIDs = append(k.SigningSubkeyIDs, sub.PublicKey.KeyIdString())
	}
	return k, nil
}
