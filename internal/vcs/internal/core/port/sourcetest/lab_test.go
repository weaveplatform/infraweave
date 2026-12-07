package sourcetest

import (
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/vcs/labrepo"
)

// fatalRecorder records the message a Fatalf would end the test with.
type fatalRecorder struct {
	testing.TB

	message string
}

func (f *fatalRecorder) Fatalf(format string, args ...any) { f.message = fmt.Sprintf(format, args...) }

// TestUnitLabEnv checks that LabEnv fails a test whose lab is not
// configured, naming the variable, and returns the lab that is.
func TestUnitLabEnv(t *testing.T) {
	t.Setenv(labrepo.EnvHost, "")
	unset := &fatalRecorder{TB: t}
	LabEnv(unset, labrepo.EnvHost)
	if !strings.Contains(unset.message, labrepo.EnvHost) {
		t.Errorf("an unset lab failed with %q; want it to name %s", unset.message, labrepo.EnvHost)
	}
	t.Setenv(labrepo.EnvHost, "https://gitlab.example")
	if lab := LabEnv(t, labrepo.EnvHost); lab.Host != "https://gitlab.example" {
		t.Errorf("LabEnv = %+v", lab)
	}
}

// TestUnitLabRoots checks that LabRoots's client trusts the container's
// certificate, and that a missing file or one with no certificate fails.
func TestUnitLabRoots(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	ca := filepath.Join(t.TempDir(), "ca.pem")
	block := &pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}
	if err := os.WriteFile(ca, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	_, client := LabRoots(t, ca)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("a client trusting the lab's certificate = %v", err)
	}
	_ = resp.Body.Close()

	empty := filepath.Join(t.TempDir(), "empty.pem")
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := labRoots(t, empty); !errors.Is(err, ErrNoCertificate) {
		t.Errorf("a file with no certificate = %v", err)
	}
	if _, err := labRoots(t, filepath.Join(t.TempDir(), "gone.pem")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing file = %v", err)
	}
}

func TestUnitLab(t *testing.T) {
	r := Lab(port.Repository{Name: "infra"}, port.Repository{Name: "gone"})
	if r.Repo.Name != "infra" || r.Missing.Name != "gone" || r.Head != labrepo.Head ||
		r.Base != labrepo.Base || r.Tagged != labrepo.Tagged || string(r.Content) != labrepo.Content ||
		!slices.Equal(r.Changed, labrepo.Changed()) {
		t.Errorf("Lab = %+v", r)
	}
}

// TestUnitReads checks that a ref advertisement reads, that a refusal of
// any kind, a sign-in page among them, does not, and that a server error,
// no answer and a URL that does not parse are errors; and that Scope
// holds a credential to what it should read.
func TestUnitReads(t *testing.T) {
	r := chi.NewRouter()
	r.Get("/{repo}/info/refs", func(w http.ResponseWriter, req *http.Request) {
		user, token, _ := req.BasicAuth()
		switch {
		case req.URL.Query().Get("service") != "git-upload-pack":
			w.WriteHeader(http.StatusBadRequest)
		case chi.URLParam(req, "repo") == "broken":
			w.WriteHeader(http.StatusBadGateway)
		case user != "x-token" || token != "own" && token != "wide":
			w.WriteHeader(http.StatusUnauthorized)
		case chi.URLParam(req, "repo") == "signin":
			w.Header().Set("Content-Type", "text/html")
		case chi.URLParam(req, "repo") == "other" && token != "wide":
			w.WriteHeader(http.StatusNotFound)
		default:
			w.Header().Set("Content-Type", advertisement)
		}
	})
	srv := httptest.NewServer(r)
	defer srv.Close()
	own := port.Credential{Username: "x-token", Token: []byte("own")}
	for name, c := range map[string]struct {
		url  string
		cred port.Credential
		want bool
	}{
		"its own":     {srv.URL + "/infra/", own, true},
		"another":     {srv.URL + "/other", own, false},
		"a bad token": {srv.URL + "/infra", port.Credential{Username: "x-token"}, false},
		"a sign-in":   {srv.URL + "/signin", own, false},
	} {
		if got, err := Reads(
			t.Context(),
			srv.Client(),
			c.url,
			c.cred,
		); err != nil ||
			got != c.want {
			t.Errorf("%s = %t, %v; want %t", name, got, err, c.want)
		}
	}
	if _, err := Reads(
		t.Context(),
		srv.Client(),
		srv.URL+"/broken",
		own,
	); !errors.Is(
		err,
		ErrHost,
	) {
		t.Errorf("a server error = %v", err)
	}
	for name, url := range map[string]string{
		"no answer": "http://127.0.0.1:1/infra",
		"no URL":    "http://[::1/infra",
	} {
		if _, err := Reads(t.Context(), srv.Client(), url, own); err == nil {
			t.Errorf("%s read", name)
		}
	}

	Scope(t, srv.Client(), own, srv.URL+"/infra", srv.URL+"/other", false)
	Scope(t, srv.Client(), port.Credential{Username: "x-token", Token: []byte("wide")},
		srv.URL+"/infra", srv.URL+"/other", true)
}
