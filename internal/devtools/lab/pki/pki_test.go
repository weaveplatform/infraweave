package pki

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

func certificate(t *testing.T, path string) *x509.Certificate {
	t.Helper()
	data, err := repofiles.Read(t, path)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(data)
	if block == nil || block.Type != "CERTIFICATE" {
		t.Fatalf("%s holds no certificate", path)
	}
	c, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestUnitIssueWritesAPrivateFixtureThatVerifies(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pki")
	if err := Issue(dir); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 3 || names[0] != CA || names[1] != Certificate || names[2] != Key {
		t.Fatalf("fixture files = %v", names)
	}
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{dir: 0o700 | os.ModeDir, filepath.Join(dir, CA): 0o600, filepath.Join(dir, Certificate): 0o600, filepath.Join(dir, Key): 0o600} {
			if info, err := os.Stat(path); err != nil || info.Mode() != want {
				t.Errorf("%s mode = %v, %v; want %v", path, info.Mode(), err, want)
			}
		}
	}
	roots := x509.NewCertPool()
	roots.AddCert(certificate(t, filepath.Join(dir, CA)))
	server := certificate(t, filepath.Join(dir, Certificate))
	for _, name := range []string{"localhost", "127.0.0.1", "::1"} {
		if _, err := server.Verify(x509.VerifyOptions{DNSName: name, Roots: roots}); err != nil {
			t.Errorf("the certificate does not verify for %s: %v", name, err)
		}
	}
	keyPEM, err := repofiles.Read(t, filepath.Join(dir, Key))
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(keyPEM)
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if ecKey, ok := key.(*ecdsa.PrivateKey); err != nil || !ok || !ecKey.PublicKey.Equal(server.PublicKey) {
		t.Error("the key is not the certificate's ECDSA key")
	}
}

func TestUnitIssueSignsDexAndTheServerFrontWithTheSameCA(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pki")
	if err := Issue(dir, Dex, Server); err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(certificate(t, filepath.Join(dir, CA)))
	for service, name := range map[string]string{"gitea": "gitea", Dex: "dex", Server: "127.0.0.1"} {
		c := certificate(t, filepath.Join(dir, CertificateOf(service)))
		if _, err := c.Verify(x509.VerifyOptions{DNSName: name, Roots: roots}); err != nil {
			t.Errorf("%s's certificate does not verify for %s: %v", service, name, err)
		}
		if _, err := os.Stat(filepath.Join(dir, KeyOf(service))); err != nil {
			t.Errorf("%s's key: %v", service, err)
		}
	}
}

func TestUnitIssueNeverReplacesAFixture(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pki")
	if err := Issue(dir); err != nil {
		t.Fatal(err)
	}
	before, err := repofiles.Read(t, filepath.Join(dir, CA))
	if err != nil {
		t.Fatal(err)
	}
	if err := Issue(dir); !errors.Is(err, ErrTLS) {
		t.Fatalf("a second Issue = %v", err)
	}
	after, err := repofiles.Read(t, filepath.Join(dir, CA))
	if err != nil || !bytes.Equal(before, after) {
		t.Error("a refused Issue changed the CA")
	}
	if err := Issue(""); !errors.Is(err, ErrTLS) {
		t.Errorf("Issue without a directory = %v", err)
	}
	if err := Issue(filepath.Join(t.TempDir(), "missing", "pki")); !errors.Is(err, ErrTLS) {
		t.Errorf("Issue below a missing directory = %v", err)
	}
}

func TestUnitIssueCommand(t *testing.T) {
	load := func(c *cobra.Command) (Settings, error) {
		d, err := c.Flags().GetString("directory")
		return Settings{Directory: d}, err
	}
	dir := filepath.Join(t.TempDir(), "pki")
	var out bytes.Buffer
	cmd := NewCommand(load)
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"issue", "--directory", dir})
	if err := cmd.Execute(); err != nil || out.Len() != 0 {
		t.Fatalf("tls issue = %v, printed %q", err, out.String())
	}
	if _, err := os.Stat(filepath.Join(dir, Key)); err != nil {
		t.Error(err)
	}
	failing := NewCommand(func(*cobra.Command) (Settings, error) { return Settings{}, ErrTLS })
	failing.SetArgs([]string{"issue"})
	if err := failing.Execute(); !errors.Is(err, ErrTLS) {
		t.Errorf("a load failure = %v", err)
	}
	failing.SetArgs(nil)
	failing.SetOut(&out)
	if err := failing.Execute(); err != nil {
		t.Errorf("tls alone = %v", err)
	}
}
