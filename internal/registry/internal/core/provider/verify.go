package provider

import (
	"bufio"
	"bytes"
	"crypto"
	"crypto/fips140"
	"errors"
	"fmt"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
)

// ErrSignature is a SHA256SUMS file its version's key did not sign.
var ErrSignature = errors.New("the version's key did not sign its SHA256SUMS file")

// ErrArchiveNotListed is a registered archive the SHA256SUMS file does
// not list.
var ErrArchiveNotListed = errors.New("the SHA256SUMS file does not list the archive")

// ErrArchiveChecksum is a registered archive whose SHA-256 is not the one
// the SHA256SUMS file lists.
var ErrArchiveChecksum = errors.New("the SHA256SUMS file lists another checksum for the archive")

// Archive is a registered platform's archive: its file name, as
// ArchiveName gives it, and its registered SHA-256 as hex.
type Archive struct {
	Name   string
	SHA256 string
}

// ArchiveName is the file name of the archive of provider typ's version
// number for os and arch, as GoReleaser's configuration for a provider
// names it and spacectl requires.
//
// ref: report 15 § 10.3, step 6
func ArchiveName(typ, number, os, arch string) string {
	return fmt.Sprintf("terraform-provider-%s_%s_%s_%s.zip", typ, number, os, arch)
}

// Verify checks that the key armor holds signed sums with signature, and
// that sums lists each of archives with its SHA-256, answering the first
// failure.
//
// The signature's hash is read before the library computes it: a
// signature made with SHA-1 fails, as a server that enforces FIPS 140-3
// cannot compute SHA-1 and the answer must not depend on that mode. The
// key is read with enforcement lifted, a version 4 key's fingerprint being
// its SHA-1, which only names it; the signature is checked with it on.
//
// ref: Spacelift's request docs, "Verify Version"; decision 0014 § "Provider versions"; decision 0013 § "FIPS 140-3"; C365
func Verify(armor string, sums, signature []byte, archives []Archive) error {
	p, err := packet.Read(bytes.NewReader(signature))
	s, ok := p.(*packet.Signature)
	switch {
	case err != nil || !ok:
		return fmt.Errorf("%w: the file holds no signature", ErrSignature)
	case s.Hash == crypto.SHA1:
		return fmt.Errorf("%w: the signature is made with SHA-1", ErrSignature)
	}
	var ring openpgp.EntityList
	fips140.WithoutEnforcement(func() {
		ring, err = openpgp.ReadArmoredKeyRing(strings.NewReader(armor))
	})
	if err != nil {
		return fmt.Errorf("%w: the key: %w", ErrSignature, err)
	}
	if _, err := openpgp.CheckDetachedSignature(ring, bytes.NewReader(sums), bytes.NewReader(signature), nil); err != nil {
		return fmt.Errorf("%w: %w", ErrSignature, err)
	}
	for _, a := range archives {
		sum, ok := listed(sums, a.Name)
		switch {
		case !ok:
			return fmt.Errorf("%w: %s", ErrArchiveNotListed, a.Name)
		case !strings.EqualFold(sum, a.SHA256):
			return fmt.Errorf("%w: %s", ErrArchiveChecksum, a.Name)
		}
	}
	return nil
}

// listed answers the hex SHA-256 sums lists for file, each of its lines a
// sum, two spaces and a file name.
func listed(sums []byte, file string) (string, bool) {
	s := bufio.NewScanner(bytes.NewReader(sums))
	for s.Scan() {
		sum, name, ok := strings.Cut(s.Text(), "  ")
		if ok && name == file {
			return sum, true
		}
	}
	return "", false
}
