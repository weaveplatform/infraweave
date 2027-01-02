package workeridentity

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/hostidentity/identityfake"
)

const serviceAccount = "system:serviceaccount:iw-workers:workers-worker-controller"

// projected writes tok where the Pod's projected token is mounted.
func projected(t *testing.T, tok string) string {
	t.Helper()
	file := filepath.Join(t.TempDir(), "azure-identity-token")
	if err := os.WriteFile(file, []byte(tok), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(federatedTokenFile, file)
	return file
}

// The cluster replaces the file's token before it expires, so each
// request reads the file and none answers a token kept from before.
func TestUnitKubernetesServiceAccountReadsTheFileEachTime(t *testing.T) {
	f := platform(t)
	s := New(nil)
	first := f.Project(serviceAccount)
	file := projected(t, first+"\n")
	if tok, err := s.Token(t.Context(), KubernetesServiceAccount, audience); err != nil || tok != first {
		t.Fatalf("Token = %v", err)
	}
	rotated := f.Project(serviceAccount)
	if err := os.WriteFile(file, []byte(rotated), 0o600); err != nil {
		t.Fatal(err)
	}
	if tok, err := s.Token(t.Context(), KubernetesServiceAccount, audience); err != nil || tok != rotated {
		t.Fatalf("after the rotation: %v", err)
	}
	if f.Issuer(identityfake.Kubernetes) == "" {
		t.Fatal("the cluster has no issuer")
	}
}

func TestUnitKubernetesServiceAccountRefusals(t *testing.T) {
	f := platform(t)
	tok := f.Project(serviceAccount)
	for name, c := range map[string]struct {
		content  string
		audience string
		want     error
	}{
		"another audience": {tok, "api://infraweave-gcp", ErrProjectedAudience},
		"not a JWT":        {"opaque", audience, ErrProjectedAudience},
		"no payload":       {"a.!.c", audience, ErrProjectedAudience},
		"no claims":        {"a.bm90LWpzb24.c", audience, ErrProjectedAudience},
		"an empty file":    {"\n", audience, ErrEmpty},
	} {
		projected(t, c.content)
		if got, err := New(nil).Token(t.Context(), KubernetesServiceAccount, c.audience); !errors.Is(err, c.want) || got != "" {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
	t.Setenv(federatedTokenFile, filepath.Join(t.TempDir(), "absent"))
	if _, err := New(nil).Token(t.Context(), KubernetesServiceAccount, audience); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an absent file: %v", err)
	}
	t.Setenv(federatedTokenFile, "")
	if _, err := New(nil).Token(t.Context(), KubernetesServiceAccount, audience); !errors.Is(err, ErrNotProjected) {
		t.Errorf("no projected token: %v", err)
	}
}
