package filetoken

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
)

// Purpose is what the tokens' key is derived for; no other surface
// derives under it, so a token of another surface never opens here.
//
// ref: decision 0013 § "Derived keys"
const Purpose = "registry-file-url"

// ErrToken reports a token that is malformed, altered, expired or sealed
// under another key.
var ErrToken = errors.New("invalid registry file URL token")

// Keys derive the tokens' keys; crypt.Keyring is one. DerivedKey takes
// the data key ID a token carries, so a token sealed before a rotation
// opens until it expires.
type Keys interface {
	DeriveKey(purpose string) ([]byte, uint32, error)
	DerivedKey(purpose string, id uint32) ([]byte, error)
}

// File is the object a token names and the instant its token expires.
type File struct {
	Store   objectstore.Name
	Key     string
	Expires time.Time
}

// SealFile encodes the object key of store and its expiry as data key ID
// | store length (1) | store | key length (2) | key | expiry (8, Unix
// seconds), then the HMAC-SHA-256 of all of it under the key derived for
// Purpose, in unpadded base64url. Integers are big-endian.
//
// ref: decision 0014 § "Signed file URLs"
func SealFile(keys Keys, store objectstore.Name, key string, expires time.Time) (string, error) {
	if len(store) > math.MaxUint8 || len(key) > math.MaxUint16 {
		return "", fmt.Errorf("%w: a %d-byte store and a %d-byte key", ErrToken, len(store), len(key))
	}
	mac, id, err := keys.DeriveKey(Purpose)
	if err != nil {
		return "", fmt.Errorf("registry: seal a file URL: %w", err)
	}
	b := binary.BigEndian.AppendUint32(nil, id)
	b = append(b, byte(len(store))) //nolint:gosec // bounded above
	b = append(b, store...)
	b = binary.BigEndian.AppendUint16(b, uint16(len(key))) //nolint:gosec // bounded above
	b = append(b, key...)
	b = binary.BigEndian.AppendUint64(b, uint64(expires.Unix())) //nolint:gosec // two's complement
	h := hmac.New(sha256.New, mac)
	h.Write(b)
	return base64.RawURLEncoding.EncodeToString(h.Sum(b)), nil
}

// OpenFile decodes token, checking its MAC under the key derived from the
// data key it names, active or retiring, and that it expires after now.
// The decoding is strict, so a token has one spelling: a lenient decoder
// ignores the unused bits of the last character, and a token differing
// there would open. Every refusal is ErrToken and says no more, so a
// caller cannot tell a forged token from an expired one.
func OpenFile(keys Keys, now time.Time, token string) (File, error) {
	b, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(b) < 4+1+2+8+sha256.Size {
		return File{}, ErrToken
	}
	body, sum := b[:len(b)-sha256.Size], b[len(b)-sha256.Size:]
	mac, err := keys.DerivedKey(Purpose, binary.BigEndian.Uint32(body))
	if err != nil {
		return File{}, ErrToken
	}
	h := hmac.New(sha256.New, mac)
	h.Write(body)
	if !hmac.Equal(h.Sum(nil), sum) {
		return File{}, ErrToken
	}
	// The MAC holds, so the framing is the server's own; a body that does
	// not parse is a bug, not an attack, and is refused all the same.
	rest := body[4:]
	n := int(rest[0])
	if len(rest) < 1+n+2 {
		return File{}, ErrToken
	}
	store := rest[1 : 1+n]
	rest = rest[1+n:]
	m := int(binary.BigEndian.Uint16(rest))
	if len(rest) != 2+m+8 {
		return File{}, ErrToken
	}
	f := File{
		Store:   objectstore.Name(store),
		Key:     string(rest[2 : 2+m]),
		Expires: time.Unix(int64(binary.BigEndian.Uint64(rest[2+m:])), 0), //nolint:gosec // two's complement
	}
	if !now.Before(f.Expires) {
		return File{}, ErrToken
	}
	return f, nil
}
