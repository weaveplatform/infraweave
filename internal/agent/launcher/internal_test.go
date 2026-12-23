package launcher

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/agent/agenttest"
	"github.com/weaveplatform/infraweave/internal/agent/client"
	"github.com/weaveplatform/infraweave/internal/agent/cloudauth"
	"github.com/weaveplatform/infraweave/internal/agent/config"
	"github.com/weaveplatform/infraweave/internal/agent/executor"
	"github.com/weaveplatform/infraweave/internal/agent/wire"
)

func TestUnitIdentityKeys(t *testing.T) {
	pool, err := agenttest.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	block, _ := pem.Decode(pool.Key)
	sec1, err := x509.ParseECPrivateKey(block.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(sec1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := newIdentity(
		pool.Token,
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}),
	); err != nil {
		t.Fatalf("a PKCS #8 key: %v", err)
	}

	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	p384DER, err := x509.MarshalECPrivateKey(p384)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaDER, err := x509.MarshalPKCS8PrivateKey(rsaKey)
	if err != nil {
		t.Fatal(err)
	}
	for name, key := range map[string][]byte{
		"not PEM":      []byte("key"),
		"a P-384 key":  pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: p384DER}),
		"an RSA key":   pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rsaDER}),
		"a public key": pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: p384DER}),
		"garbage":      pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: []byte("x")}),
	} {
		if _, err := newIdentity(pool.Token, key); !errors.Is(err, ErrIdentity) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnitIdentityTokens(t *testing.T) {
	pool, err := agenttest.NewPool()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(pool.Token)
	if err != nil {
		t.Fatal(err)
	}
	var tok poolToken
	if err := json.Unmarshal(raw, &tok); err != nil {
		t.Fatal(err)
	}
	encode := func(edit func(*poolToken)) string {
		t := tok
		edit(&t)
		b, _ := json.Marshal(t)
		return base64.StdEncoding.EncodeToString(b)
	}
	for name, token := range map[string]string{
		"not base64":      "%%",
		"not JSON":        base64.StdEncoding.EncodeToString([]byte("[")),
		"another version": encode(func(t *poolToken) { t.Version = 2 }),
		"no endpoint":     encode(func(t *poolToken) { t.Endpoint = "" }),
		"no certificate":  encode(func(t *poolToken) { t.Certificate = "" }),
		"a bad certificate": encode(func(t *poolToken) {
			t.Certificate = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("x")}))
		}),
	} {
		if _, err := newIdentity(token, pool.Key); !errors.Is(err, ErrIdentity) {
			t.Errorf("%s: %v", name, err)
		}
	}
	id, err := newIdentity(" "+pool.Token+"\n", pool.Key)
	if err != nil || id.pool != pool.ID || id.endpoint != agenttest.Endpoint {
		t.Fatalf("a token with surrounding space: %+v, %v", id, err)
	}
}

func TestUnitState(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	store := FileStore(dir)
	if s, err := store.Load(ctx); err != nil || s != (State{}) {
		t.Fatalf("no state: %+v, %v", s, err)
	}
	if err := store.Forget(ctx); err != nil {
		t.Fatalf("forget no state: %v", err)
	}
	if err := os.Mkdir(filepath.Join(dir, stateFile+".tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(ctx, State{Pool: "p"}); err == nil {
		t.Fatal("save over a directory")
	}

	dir = t.TempDir()
	store = FileStore(dir)
	want := State{
		Pool: "p", Worker: "w", Run: "r", Assigned: wire.AssignmentStatePREPARINGAPPLY, StateVersion: 4,
		PreparingDeadline: time.Unix(1700000000, 0).UTC(), Kill: true,
		Exit: &wire.ContainerExit{Code: 137, Reason: wire.Killed},
	}
	if err := store.Save(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(ctx)
	if err != nil || got.Exit == nil || *got.Exit != *want.Exit {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	got.Exit, want.Exit = nil, nil
	if got != want {
		t.Fatalf("Load = %+v, want %+v", got, want)
	}
	reset := got
	reset.reset()
	if reset != (State{Pool: "p", Worker: "w"}) {
		t.Fatalf("reset = %+v", reset)
	}

	dir = t.TempDir()
	store = FileStore(dir)
	if err := os.MkdirAll(filepath.Join(dir, stateFile, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(ctx, State{Pool: "p"}); err == nil {
		t.Fatal("save renamed over a directory")
	}
	if err := store.Forget(ctx); err == nil {
		t.Fatal("forget removed a directory")
	}

	api := client.New("http://launcher.invalid", down{})
	var log bytes.Buffer
	l := &Launcher{api: api, d: Deps{
		Config: config.Launcher{CacheDir: dir}, Log: slog.New(slog.NewTextHandler(&log, nil)),
		Store: store,
	}}
	l.saveOrLog(t.Context())
	l.deregister(t.Context(), "stopped")
	if got := log.String(); !strings.Contains(got, `msg="save the worker"`) ||
		!strings.Contains(got, `msg="forget the worker"`) {
		t.Fatalf("log: %s", got)
	}
}

func TestUnitTruncate(t *testing.T) {
	for _, c := range []struct {
		s    string
		n    int
		want string
	}{
		{"abc", 3, "abc"},
		{"abc", 2, "ab"},
		{"aé", 2, "a"},
		{"é", 1, ""},
	} {
		if got := truncate(c.s, c.n); got != c.want {
			t.Errorf("truncate(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
	}
}

func TestUnitLinesSplitsALongLine(t *testing.T) {
	var log bytes.Buffer
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	w := &lines{
		log: slog.New(slog.NewJSONHandler(&log, nil)),
		now: func() time.Time { return at },
	}
	w.named("run-1")
	if _, err := w.Write(bytes.Repeat([]byte("x"), maxLine+1)); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(log.String(), `"msg":"runner output"`); n != 1 {
		t.Fatalf("%d lines logged of a line longer than maxLine", n)
	}
	if !w.last().Equal(at) {
		t.Fatalf("last line at %s, want %s", w.last(), at)
	}
	w.mark(at.Add(-time.Minute))
	if !w.last().Equal(at) {
		t.Fatal("an earlier mark moved the last line back")
	}
	if len(w.buf) != 0 {
		t.Fatalf("%d bytes held", len(w.buf))
	}
}

// down is a worker API that cannot be reached.
type down struct{}

func (down) Do(*http.Request) (*http.Response, error) { return nil, errors.New("unreachable") }

// TestUnitWorkspaceDir checks that a run ID that is a path, or that
// names the workspaces directory itself, names no workspace, so no
// workspace is made or removed outside the cache's workspaces, and that
// the refused removal is logged.
func TestUnitWorkspaceDir(t *testing.T) {
	var log bytes.Buffer
	cache := t.TempDir()
	l := &Launcher{d: Deps{
		Config: config.Launcher{CacheDir: cache}, Log: slog.New(slog.NewTextHandler(&log, nil)),
	}}
	if dir, err := l.workspaceDir("01JRUN"); err != nil ||
		dir != filepath.Join(cache, "workspaces", "01JRUN") {
		t.Fatalf("a run ID: %s, %v", dir, err)
	}
	for _, run := range []string{"", ".", "..", "../x", "a/b", `a\b`, "/abs"} {
		if _, err := l.workspaceDir(run); !errors.Is(err, errRun) {
			t.Errorf("%q: %v", run, err)
		}
	}
	if err := os.WriteFile(filepath.Join(cache, "keep"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	l.dropWorkspace(t.Context(), "..", nil)
	if _, err := os.Stat(filepath.Join(cache, "keep")); err != nil ||
		!strings.Contains(log.String(), "remove the run's workspace") {
		t.Fatalf("a run ID of ..: %v, %s", err, log.String())
	}
}

// TestUnitDropWorkspaceHandsBack checks that a workspace whose removal is
// refused, as one a killed runner left closed is, is handed back by the
// run's container and removed; that one the container fails to hand back
// stays, and the refusal and the failure are logged; and that a run ID
// that names no workspace is never handed back.
func TestUnitDropWorkspaceHandsBack(t *testing.T) {
	switch {
	case runtime.GOOS == "windows":
		t.Skip("a directory's mode does not stop its removal on Windows")
	case os.Geteuid() == 0:
		t.Skip("root removes a directory whatever its mode")
	}
	var log bytes.Buffer
	l := &Launcher{d: Deps{
		Config: config.Launcher{CacheDir: t.TempDir()},
		Log:    slog.New(slog.NewTextHandler(&log, nil)),
	}}
	e := agenttest.NewExecutor()
	if _, err := e.Start(t.Context(), executor.Job{Worker: "w", Run: "01JRUN"}); err != nil {
		t.Fatal(err)
	}
	c := e.Container("w")
	ws, err := l.workspaceDir("01JRUN")
	if err != nil {
		t.Fatal(err)
	}
	closed := filepath.Join(ws, ".terraform")
	shut := func(t *testing.T) {
		t.Helper()
		if err := os.MkdirAll(closed, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(closed, "terraform.tfstate"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(closed, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(closed, 0o700) })
	}

	shut(t)
	c.OnHandBack(func() error { return os.Chmod(closed, 0o700) })
	l.dropWorkspace(t.Context(), "01JRUN", c)
	if _, err := os.Stat(ws); !errors.Is(err, fs.ErrNotExist) || c.HandedBack() != 1 ||
		log.Len() != 0 {
		t.Fatalf("handed back: %v, %d hand-backs, log %s", err, c.HandedBack(), log.String())
	}

	shut(t)
	c.OnHandBack(func() error { return errors.New("no hand-back") })
	l.dropWorkspace(t.Context(), "01JRUN", c)
	if _, err := os.Stat(closed); err != nil || c.HandedBack() != 2 ||
		!strings.Contains(log.String(), "permission denied") ||
		!strings.Contains(log.String(), "no hand-back") {
		t.Fatalf("not handed back: %v, %d hand-backs, log %s", err, c.HandedBack(), log.String())
	}

	l.dropWorkspace(t.Context(), "..", c)
	if c.HandedBack() != 2 {
		t.Errorf("a run ID of .. handed back")
	}
}

// TestUnitNewClient checks that the launcher's client refuses a server
// whose certificate the system's roots do not issue, and reaches it once
// the roots hold its CA.
func TestUnitNewClient(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(srv.Close)
	get := func(c *http.Client) error {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := c.Do(req)
		if err == nil {
			resp.Body.Close()
		}
		return err
	}
	if err := get(newClient(nil)); err == nil {
		t.Fatal("the system's roots trust the test server")
	}
	roots := x509.NewCertPool()
	roots.AddCert(srv.Certificate())
	if err := get(newClient(roots)); err != nil {
		t.Fatal(err)
	}
}

// A cloud's own words for refusing an assumption stay out of the run's
// note, so the launcher's log is where an operator reads them.
func TestUnitAFailedPreparationsLogCarriesWhatTheCloudSaid(t *testing.T) {
	refused := &cloudauth.Failed{
		Integration: "Worker", Role: "arn:aws:iam::000000000000:role/r", Code: "InvalidIdentityToken",
		Reason: "AWS STS failed: InvalidIdentityToken.", Detail: "Incorrect token audience",
	}
	wrapped := fmt.Errorf("the preparing deadline passed: %w", refused)
	if got := preparationFailure("run-1", wrapped); !slices.Equal(got, []any{"run", "run-1", "error", error(wrapped), "detail", "Incorrect token audience"}) {
		t.Errorf("a refused assumption logs %v", got)
	}
	token := &cloudauth.Presented{Issuer: "https://issuer.example", Audience: "seen", Asked: "asked"}
	google := &cloudauth.GCPFailed{Integration: "gcp:infra", Stage: cloudauth.StageExchange, Code: "invalid_grant", Detail: "The issuer does not match", Presented: token}
	if got := preparationFailure("run-3", google); !slices.Equal(got, []any{
		"run", "run-3", "error", error(google), "detail", "The issuer does not match",
		"token_issuer", "https://issuer.example", "token_audience", "seen", "asked_audience", "asked",
	}) {
		t.Errorf("a refused exchange logs %v", got)
	}
	plain := errors.New("no container runtime")
	if got := preparationFailure("run-2", plain); !slices.Equal(got, []any{"run", "run-2", "error", plain}) {
		t.Errorf("another failure logs %v", got)
	}
}
