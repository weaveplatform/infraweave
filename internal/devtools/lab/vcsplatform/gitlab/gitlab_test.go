package gitlab

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/vcsplatformtest"
)

func TestUnitGitLabFailuresKeepTheFixtureAndCredentialsPrivate(t *testing.T) {
	unavailable := errors.New("Docker is unavailable")
	r := platform.Run{Directory: t.TempDir(), Owner: journal.NewOwner()}
	runner := vcsplatformtest.Runner(func(command.Spec) error { return unavailable })
	fixture, err := New(r, Settings{Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.waitReady(t.Context()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("readiness without a CA = %v", err)
	}
	if err := fixture.Up(t.Context()); !errors.Is(err, unavailable) {
		t.Errorf("start without Docker = %v", err)
	}
	if err := fixture.Up(t.Context()); !errors.Is(err, os.ErrExist) {
		t.Errorf("start did not refuse the existing TLS fixture: %v", err)
	}
	if err := fixture.mintToken(t.Context()); !errors.Is(err, unavailable) {
		t.Errorf("mint token without Docker = %v", err)
	}
	if err := fixture.Down(t.Context()); !errors.Is(err, unavailable) {
		t.Errorf("cleanup without Docker = %v", err)
	}
	if fixture.String() != "[GitLab lab service]" || fmt.Sprintf("%+v", fixture) != fixture.String() {
		t.Error("formatting the fixture exposed its internal state")
	}
}

func TestUnitGitLabFixtureOwnsItsTLSAndTokenThroughCleanup(t *testing.T) {
	port, start := vcsplatformtest.TLS(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/users/sign_in" {
			t.Errorf("readiness requested %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusOK)
	}))
	r := platform.Run{Directory: t.TempDir(), Owner: journal.NewOwner()}
	dir := filepath.Join(r.Directory, "gitlab-tls")
	key := filepath.Join(dir, pki.Key)
	var running bool
	var token string
	runner := vcsplatformtest.Runner(func(spec command.Spec) error {
		switch spec.Args[0] {
		case "run":
			if !slices.Contains(spec.Args, journal.OwnerLabel+"="+r.Owner) {
				t.Error("the GitLab container is not labelled with the owner")
			}
			running = true
			return start(filepath.Join(dir, pki.Certificate), key)
		case "exec":
			for _, entry := range spec.Env {
				if value, ok := strings.CutPrefix(entry, adminTokenEnv+"="); ok {
					token = value
				}
			}
			if token == "" || slices.Contains(spec.Args, token) {
				t.Error("GitLab token was not passed through the private environment")
			}
		case "ps":
			if !slices.Contains(spec.Args, "label="+journal.OwnerLabel+"="+r.Owner) {
				t.Error("GitLab cleanup did not require the owner label")
			}
			if running {
				_, _ = io.WriteString(spec.Stdout, strings.Repeat("a", 64)+"\n")
			}
		case "rm":
			running = false
		default:
			t.Errorf("unsupported fixture command %s", spec.Args[0])
		}
		return nil
	})
	fixture, err := New(r, Settings{Port: port, Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(fixture.RepositoryEnv(), "GITLAB_TOKEN="+token) || len(token) != 20 || !running {
		t.Error("GitLab did not start or did not give the repository stage its token")
	}
	if err := fixture.Down(t.Context()); err != nil || running {
		t.Fatalf("GitLab cleanup = %v, running = %t", err, running)
	}
	if _, err := os.Stat(key); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("GitLab cleanup left its private key: %v", err)
	}
}
