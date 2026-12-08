package bitbucketdatacenter

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
)

func TestUnitTheKeystoreNeedsTheWholeFixture(t *testing.T) {
	for name, spoil := range map[string]func(dir string) error{
		"no key":      func(dir string) error { return os.Remove(filepath.Join(dir, pki.Key)) },
		"key not PEM": func(dir string) error { return os.WriteFile(filepath.Join(dir, pki.Key), []byte("key"), 0o600) },
		"key not PKCS #8": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, pki.Key), []byte("-----BEGIN PRIVATE KEY-----\nAAAA\n-----END PRIVATE KEY-----\n"), 0o600)
		},
		"no certificate": func(dir string) error { return os.Remove(filepath.Join(dir, pki.Certificate)) },
		"certificate not X.509": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, pki.CA), []byte("-----BEGIN CERTIFICATE-----\nAAAA\n-----END CERTIFICATE-----\n"), 0o600)
		},
	} {
		dir := filepath.Join(t.TempDir(), "pki")
		if err := pki.Issue(dir); err != nil {
			t.Fatal(err)
		}
		if err := spoil(dir); err != nil {
			t.Fatal(err)
		}
		if _, err := encode(dir, "password"); !errors.Is(err, ErrStart) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
