// Package gpg is the registry's GPG key logic: reading an account's
// ASCII-armoured public key, refusing secret key material, and the
// lifecycle of the account's registered keys, which are described and
// revoked but never deleted.
//
// # Input and output
//
// Parse takes ASCII armour and answers the Key it holds: its primary
// key's long key ID, the IDs of its signing subkeys and the armour as
// given, or ErrPrivateKey or ErrNotAKey. Service takes a principal and a
// key's create, ID or change and answers the key as the store keeps it,
// or a *kernel.Invalid, a *Missing, a *Revoked or the store's refusals.
//
// # Dependencies
//
// It imports the registry's port, internal/kernel, platform/tx and
// github.com/ProtonMail/go-crypto/openpgp, which reads the armour with
// FIPS 140-3 enforcement lifted, since a version 4 key's fingerprint is
// its SHA-1.
package gpg
