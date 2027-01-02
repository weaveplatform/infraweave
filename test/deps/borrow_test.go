package deps

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

func borrowedServices(t *testing.T) Borrowed {
	t.Helper()
	return Borrowed{
		PostgresContainer:   strings.Repeat("a", 64),
		PostgresDSN:         "postgres://infraweave:infraweave@127.0.0.1:5432/infraweave?sslmode=disable",
		ObjectStoreEndpoint: "http://127.0.0.1:9000",
		GiteaURL:            "https://127.0.0.1:3000",
		GiteaCAFile:         filepath.Join(t.TempDir(), "ca.pem"),
	}
}

func TestUnitBorrowingNamespacesAndPKI(t *testing.T) {
	pki := filepath.Join(t.TempDir(), "pki")
	if err := os.Mkdir(pki, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteFixturePKI(pki); err != nil {
		t.Fatal(err)
	}
	b := borrowedServices(t)
	b.GiteaCAFile = filepath.Join(pki, "gitea-ca.pem")
	a, c := &Dependencies{}, &Dependencies{}
	for _, d := range []*Dependencies{a, c} {
		if err := d.Borrow(b); err != nil {
			t.Fatal(err)
		}
		if len(d.namespace) != 16 || d.Serial() <= 0 {
			t.Fatal("missing fixture namespace")
		}
		g, err := d.borrowedGitea()
		if err != nil || g.URL != b.GiteaURL || g.CAFile != b.GiteaCAFile {
			t.Fatalf("borrowed Gitea TLS: %v", err)
		}
		store, err := d.ObjectStore(t.Context())
		if err != nil || store.Endpoint != b.ObjectStoreEndpoint || store.c != nil {
			t.Fatal("started a replacement object store")
		}
		g, err = d.Gitea(t.Context())
		if err != nil || g.URL != b.GiteaURL {
			t.Fatalf("borrowed Gitea: %v", err)
		}
		if err := d.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if a.namespace == c.namespace || a.Serial() == c.Serial() {
		t.Fatal("independent processes can share fixture names")
	}
	if err := os.WriteFile(b.GiteaCAFile, []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.borrowedGitea(); !errors.Is(err, ErrBorrowed) {
		t.Fatal("invalid CA passed")
	}
	if err := os.Remove(b.GiteaCAFile); err != nil {
		t.Fatal(err)
	}
	if _, err := a.borrowedGitea(); !errors.Is(err, ErrBorrowed) {
		t.Fatal("missing CA passed")
	}
}

func TestUnitFixturePKISignsEachServiceForItsAliasAndLoopback(t *testing.T) {
	dir := t.TempDir()
	if err := WriteFixturePKI(dir, "dex", "server"); err != nil {
		t.Fatal(err)
	}
	ca, err := repofiles.Read(t, filepath.Join(dir, "gitea-ca.pem"))
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		t.Fatal("the CA holds no certificate")
	}
	for _, service := range []string{"gitea", "dex", "server"} {
		raw, err := repofiles.Read(t, filepath.Join(dir, service+"-cert.pem"))
		if err != nil {
			t.Fatal(err)
		}
		block, _ := pem.Decode(raw)
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{service, "127.0.0.1", "localhost"} {
			if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, DNSName: name}); err != nil {
				t.Errorf("%s's certificate for %s: %v", service, name, err)
			}
		}
		if _, err := cert.Verify(x509.VerifyOptions{Roots: roots, DNSName: "other"}); err == nil {
			t.Errorf("%s's certificate verifies for a name it was not issued for", service)
		}
		if _, err := os.Stat(filepath.Join(dir, service+"-key.pem")); err != nil {
			t.Errorf("%s's key: %v", service, err)
		}
	}
}
