package workbench

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/moby/moby/client"
	"github.com/testcontainers/testcontainers-go"

	"github.com/weaveplatform/infraweave/test/deps"
)

func TestUnitATunnelIsProvenAndEndsWithItsContainer(t *testing.T) {
	var did []string
	note := func(what string, err error) func(context.Context) error {
		return func(context.Context) error { did = append(did, what); return err }
	}
	open := func(_ context.Context, directory, origin string) (string, func(context.Context) error, error) {
		if info, err := os.Stat(directory); err != nil || info.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/' {
			t.Errorf("the session's directory is not private: %v, %v", info, err)
		}
		return "https://a.example.com to " + origin, note("stop", nil), nil
	}
	unproven := errors.New("unproven")
	l := Local{Listen: "127.0.0.1:1", Directory: t.TempDir()}
	public, end, err := quick(t.Context(), l, open, func(_ context.Context, _, address string) error {
		did = append(did, "prove "+address)
		return unproven
	}, note("remove", nil))
	if public != "https://a.example.com to http://127.0.0.1:1" || !errors.Is(err, unproven) || end == nil {
		t.Fatalf("quick = %s, %v", public, err)
	}
	if err := end(t.Context()); err != nil || !slices.Equal(did, []string{"prove 127.0.0.1:1", "stop", "remove"}) {
		t.Errorf("it did %v, %v", did, err)
	}
	if _, _, err := quick(t.Context(), l, open, nil, nil); !errors.Is(err, os.ErrExist) {
		t.Errorf("a second tunnel in the directory = %v", err)
	}

	did, l.Directory = nil, t.TempDir()
	refused := errors.New("refused")
	_, end, err = quick(t.Context(), l, func(context.Context, string, string) (string, func(context.Context) error, error) {
		return "", nil, refused
	}, nil, note("remove", nil))
	if !errors.Is(err, refused) || end(t.Context()) != nil || !slices.Equal(did, []string{"remove"}) {
		t.Errorf("a refused tunnel = %v, did %v", err, did)
	}
}

func TestAccTheTunnelsContainerHasALabelToBeReapedByAndNoSecret(t *testing.T) {
	options(t, nil)
	engine, err := testcontainers.NewDockerClientWithOpts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = engine.Close() }()
	dir := t.TempDir()
	q, remove := inContainer(Local{Directory: dir, Network: "container:abc", Docker: engine})
	cmd, err := q.Process(t.Context(), filepath.Join(dir, "cloudflared"), "http://127.0.0.1:1", dir)
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Join(cmd.Args, " ")
	for _, want := range []string{"--network container:abc", "--rm", "org.testcontainers.sessionId=" + testcontainers.SessionID(), " tunnel --config ", "--url http://127.0.0.1:1"} {
		if !strings.Contains(line, want) {
			t.Errorf("%q is not in %s", want, line)
		}
	}
	if strings.Contains(line, "--env") {
		t.Errorf("the container gets a variable: %s", line)
	}
	if _, err := q.Process(t.Context(), "cloudflared", "http://example.com", dir); err == nil {
		t.Error("a tunnel to another machine was made")
	}
	if err := remove(t.Context()); err != nil {
		t.Error(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := remove(ctx); err == nil {
		t.Error("a removal that could not list the containers succeeded")
	}
	if _, err := q.Process(ctx, "cloudflared", "http://127.0.0.1:1", dir); err == nil {
		t.Error("a tunnel started while an earlier container may be left")
	}
}

// TestAccRunsShareTheForwardersNetwork starts the forwarder on every system,
// though a Bench needs it only where Docker runs in a virtual machine.
func TestAccRunsShareTheForwardersNetwork(t *testing.T) {
	o := options(t, nil)
	engine, err := testcontainers.NewDockerClientWithOpts(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = engine.Close() }()
	b := &Bench{o: o, forward: filepath.Join(t.TempDir(), "forward")}
	defer func() {
		if err := b.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := b.run(t.Context(), "go", []string{"GOWORK=off", "GOOS=linux", "CGO_ENABLED=0"}, "build", "-o", b.forward, "./test/acceptance/testdata/forward"); err != nil {
		t.Fatal(err)
	}
	if err := b.share(t.Context(), "8080", "9000"); err != nil {
		t.Fatal(err)
	}
	id, joined := strings.CutPrefix(b.network, "container:")
	if !joined {
		t.Fatalf("the runs' network is %q", b.network)
	}
	// 1F90 and 2328 are the ports as the kernel lists its listeners, which
	// may take a moment to be there.
	if err := deps.Eventually(t.Context(), "the forwarder to listen", func(ctx context.Context) (bool, error) {
		out, err := exec.CommandContext(ctx, "docker", "exec", id, "cat", "/proc/net/tcp").Output()
		return bytes.Contains(out, []byte("0100007F:1F90")) && bytes.Contains(out, []byte("0100007F:2328")), err
	}); err != nil {
		t.Error(err)
	}
	if err := discard(t.Context(), engine, "id", id); err != nil {
		t.Error(err)
	}
	if _, err := engine.ContainerInspect(t.Context(), id, client.ContainerInspectOptions{}); err == nil {
		t.Error("the forwarder is left")
	}
}
