package deps

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestUnitLabNamespacesAndPKI(t *testing.T) {
	root := t.TempDir()
	pki := filepath.Join(root, "pki")
	if err := os.Mkdir(pki, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := WriteFixturePKI(pki); err != nil {
		t.Fatal(err)
	}
	services := BorrowedServices{
		GiteaCAFile:         filepath.Join(pki, "gitea-ca.pem"),
		GiteaURL:            "https://127.0.0.1:3000",
		ObjectStoreEndpoint: "http://127.0.0.1:9000",
	}
	a, b := &Dependencies{}, &Dependencies{}
	for _, d := range []*Dependencies{a, b} {
		if err := d.BorrowServices(services); err != nil {
			t.Fatal(err)
		}
		if len(d.labNamespace) != 16 || d.Serial() <= 0 {
			t.Fatal("missing suite namespace")
		}
		g, err := d.labGitea()
		if err != nil || g.URL != services.GiteaURL || g.CAFile != services.GiteaCAFile {
			t.Fatalf("borrowed Gitea TLS: %v", err)
		}
		store, err := d.ObjectStore(t.Context())
		if err != nil || store.Endpoint != services.ObjectStoreEndpoint || store.c != nil {
			t.Fatal("started a replacement object store")
		}
		g, err = d.Gitea(t.Context())
		if err != nil || g.URL != services.GiteaURL {
			t.Fatalf("borrowed Gitea: %v", err)
		}
		if err := d.Close(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if a.labNamespace == b.labNamespace || a.Serial() == b.Serial() {
		t.Fatal("independent processes can share fixture names")
	}
	if err := os.WriteFile(services.GiteaCAFile, []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := a.labGitea(); !errors.Is(err, errBorrowedServices) {
		t.Fatal("invalid CA passed")
	}
	if err := os.Remove(services.GiteaCAFile); err != nil {
		t.Fatal(err)
	}
	if _, err := a.labGitea(); !errors.Is(err, errBorrowedServices) {
		t.Fatal("missing CA passed")
	}
}
