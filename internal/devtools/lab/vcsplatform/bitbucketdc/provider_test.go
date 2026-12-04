package bitbucketdc

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/vcsplatformtest"
)

func TestUnitBitbucketRefusesToProceedWithoutOpenSSL(t *testing.T) {
	unavailable := errors.New("the fixture tool is unavailable")
	r := platform.Run{Directory: t.TempDir(), Owner: journal.NewOwner()}
	p, err := New(r, Settings{Runner: vcsplatformtest.Runner(func(command.Spec) error { return unavailable })})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Check(t.Context()); !errors.Is(err, unavailable) {
		t.Errorf("preflight without OpenSSL = %v", err)
	}
	if err := p.ready(t.Context()); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("readiness without a CA = %v", err)
	}
	if err := p.Up(t.Context()); !errors.Is(err, unavailable) {
		t.Errorf("provisioning without OpenSSL = %v", err)
	}
	if err := p.Up(t.Context()); !errors.Is(err, os.ErrExist) {
		t.Errorf("startup did not refuse an existing TLS fixture: %v", err)
	}
	if err := p.Down(t.Context()); !errors.Is(err, unavailable) {
		t.Errorf("cleanup without Docker = %v", err)
	}
}

func TestUnitBitbucketFixtureKeepsCredentialsOutOfCommandArguments(t *testing.T) {
	port, start := vcsplatformtest.TLS(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/status" {
			t.Errorf("Bitbucket readiness requested %s", r.URL.Path)
		}
		_, _ = fmt.Fprint(w, `{"state":"RUNNING"}`)
	}))
	r := platform.Run{Directory: t.TempDir(), Owner: journal.NewOwner()}
	dir := filepath.Join(r.Directory, "bitbucket-tls")
	key, store := filepath.Join(dir, pki.Key), filepath.Join(dir, keystore)
	const license = "test-license"
	var running bool
	runner := vcsplatformtest.Runner(func(spec command.Spec) error {
		switch spec.Args[0] {
		case "version":
		case "pkcs12":
			if !slices.Contains(spec.Args, "env:VCS_KEYSTORE_PASSWORD") {
				t.Error("OpenSSL did not use a private keystore password")
			}
			return os.WriteFile(store, []byte("encrypted fixture"), 0o600)
		case "run":
			if !slices.Contains(spec.Env, "SETUP_LICENSE="+license) || strings.Contains(strings.Join(spec.Args, " "), license) {
				t.Error("Bitbucket's licence was not passed through the private environment")
			}
			running = true
			return start(filepath.Join(dir, pki.Certificate), key)
		case "ps":
			if running {
				_, _ = io.WriteString(spec.Stdout, strings.Repeat("b", 64)+"\n")
			}
		case "rm":
			running = false
		default:
			t.Errorf("unsupported fixture command %s", spec.Args[0])
		}
		return nil
	})
	p, err := New(r, Settings{Port: port, License: license, Runner: runner})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := p.Up(t.Context()); err != nil {
		t.Fatal(err)
	}
	if p.password == "" || !slices.Contains(p.RepositoryEnv(), "SEED_TOKEN="+p.password) {
		t.Error("Bitbucket did not supply a private repository password")
	}
	if err := p.Down(t.Context()); err != nil || running {
		t.Fatalf("Bitbucket cleanup = %v, running = %t", err, running)
	}
	for _, file := range []string{key, store} {
		if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("Bitbucket cleanup left private material: %v", err)
		}
	}
}

func TestUnitBitbucketReadinessStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := waitRunning(ctx, http.DefaultClient, "https://localhost:1/status", time.Hour); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled readiness = %v", err)
	}
}
