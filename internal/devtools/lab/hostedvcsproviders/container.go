package hostedvcsproviders

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

// dockerBound bounds each Docker CLI call but a pull and start.
const dockerBound = 2 * time.Minute

// startBound bounds a docker run, which pulls the image first.
const startBound = 15 * time.Minute

// ErrContainer is returned for a provider container that does not start,
// answer or go away.
var ErrContainer = errors.New("provider container")

// ContainerName is the name of the container a run starts for provider:
// the owner's, so a cleanup in another process finds it, and two runs on
// one Docker never share it.
func ContainerName(owner, provider string) string { return owner + "-" + provider }

// Docker runs the Docker CLI with args, its standard output to out when
// set, and env added to the process's environment: a value passed with a
// bare -e NAME stays out of the arguments, which other processes can read.
// A failure names the arguments, never env, and ends with the tail of the
// command's standard error, and of its standard output when out is nil.
func Docker(ctx context.Context, h Host, bound time.Duration, out *bytes.Buffer, env []string, args ...string) error {
	var tail tailWriter
	spec := command.Spec{Path: h.Docker, Args: args, Bound: bound, Label: "docker " + args[0], Stderr: &tail}
	if len(env) > 0 {
		spec.Env = append(os.Environ(), env...)
	}
	spec.Stdout = &tail
	if out != nil {
		spec.Stdout = out
	}
	if err := command.Run(ctx, h.Commands, spec); err != nil {
		return fmt.Errorf("%w: docker %s: %w%s", ErrContainer, strings.Join(args, " "), err, tail.suffix())
	}
	return nil
}

// RunContainer starts image detached as the container name, labelled
// with the run's owner, with the run arguments args before the image.
func RunContainer(ctx context.Context, h Host, name, image string, env []string, args ...string) error {
	full := append([]string{"run", "-d", "--name", name, "--label", journal.OwnerLabel + "=" + h.Owner}, args...)
	return Docker(ctx, h, startBound, &bytes.Buffer{}, env, append(full, image)...)
}

// Gateway is the gateway of the network the container name is on: the
// runner's side of the Docker bridge, which reaches a listener on the
// runner from inside the container.
func Gateway(ctx context.Context, h Host, name string) (string, error) {
	var out bytes.Buffer
	if err := Docker(ctx, h, dockerBound, &out, nil, "inspect", name, "--format",
		"{{range .NetworkSettings.Networks}}{{.Gateway}}{{end}}"); err != nil {
		return "", err
	}
	gateway := strings.TrimSpace(out.String())
	if gateway == "" {
		return "", fmt.Errorf("%w: %s is on no network with a gateway", ErrContainer, name)
	}
	return gateway, nil
}

// ContainerExists reports whether a container called name exists, running
// or not.
func ContainerExists(ctx context.Context, h Host, name string) (bool, error) {
	var listed bytes.Buffer
	if err := Docker(ctx, h, dockerBound, &listed, nil, "ps", "-aq", "--filter", "name=^"+name+"$"); err != nil {
		return false, err
	}
	return strings.TrimSpace(listed.String()) != "", nil
}

// RemoveContainer removes the container name, if there is one, and reads
// back that no container of that name remains.
func RemoveContainer(ctx context.Context, h Host, name string) error {
	exists, err := ContainerExists(ctx, h, name)
	if err != nil || !exists {
		return err
	}
	if err := Docker(ctx, h, dockerBound, nil, nil, "rm", "-f", name); err != nil {
		return err
	}
	exists, err = ContainerExists(ctx, h, name)
	if err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("%w: %s remains after docker rm", ErrContainer, name)
	}
	return nil
}

// Logs returns the last lines of the container's log, for a failure that
// a container did not start.
func Logs(ctx context.Context, h Host, name string) string {
	var out bytes.Buffer
	if err := Docker(ctx, h, dockerBound, &out, nil, "logs", "--tail", "50", name); err != nil {
		return ""
	}
	return out.String()
}

// Poll calls check every interval until it reports done, fails, or bound
// passes; it fails naming what check last reported.
func Poll(ctx context.Context, h Host, bound, interval time.Duration, what string, check func(context.Context) (bool, string, error)) error {
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	// Counting the checks as well as bounding the time keeps the bound
	// where the host's Wait returns at once.
	checks := max(1, int(bound/interval))
	last := "no answer"
	for i := 1; ; i++ {
		done, state, err := check(ctx)
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		if state != "" {
			last = state
		}
		if i >= checks || h.Wait(ctx, interval) != nil {
			return fmt.Errorf("%w: %s within %s: %s", ErrContainer, what, bound, last)
		}
	}
}

// Token returns n random bytes as hexadecimal, a password or token the run
// makes for a container.
func Token(n int) string {
	b := make([]byte, n)
	// crypto/rand.Read never returns an error.
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// SystemRoots is the first readable bundle of the system's trusted roots,
// or the one LAB_CA_BUNDLE names: a CA bundle a container's certificate
// joins, so git and Terraform trust both.
func SystemRoots(getenv func(string) string) (string, error) {
	if named := getenv("LAB_CA_BUNDLE"); named != "" {
		return named, nil
	}
	for _, f := range []string{"/etc/ssl/certs/ca-certificates.crt", "/etc/ssl/cert.pem"} {
		if _, err := os.Stat(f); err == nil {
			return f, nil
		}
	}
	return "", fmt.Errorf("%w: no system CA bundle; set LAB_CA_BUNDLE", ErrContainer)
}

// Bundle writes the system's roots followed by ca to file.
func Bundle(getenv func(string) string, ca, file string) error {
	roots, err := SystemRoots(getenv)
	if err != nil {
		return err
	}
	system, err := os.ReadFile(roots) //nolint:gosec // the system's CA bundle
	if err != nil {
		return fmt.Errorf("%w: the system CA bundle: %w", ErrContainer, err)
	}
	own, err := os.ReadFile(ca) //nolint:gosec // the run's own CA
	if err != nil {
		return fmt.Errorf("%w: %w", ErrContainer, err)
	}
	if err := os.WriteFile(file, append(append(system, '\n'), own...), 0o600); err != nil { //nolint:gosec // the run's own bundle
		return fmt.Errorf("%w: %w", ErrContainer, err)
	}
	return nil
}

// Mounted copies the files of the run's TLS fixture a container serves
// into a new directory below dir that the container's own users can read,
// since a container's service may not run as the runner's user.
func Mounted(dir string, files map[string]string) (string, error) {
	mount := filepath.Join(dir, "mount")
	if err := os.Mkdir(mount, 0o755); err != nil { //nolint:gosec // the container's service reads it
		return "", fmt.Errorf("%w: %w", ErrContainer, err)
	}
	for from, to := range files {
		raw, err := os.ReadFile(from) //nolint:gosec // the run's own fixture
		if err != nil {
			return "", fmt.Errorf("%w: %w", ErrContainer, err)
		}
		if err := os.WriteFile(filepath.Join(mount, to), raw, 0o644); err != nil { //nolint:gosec // the container's service reads it
			return "", fmt.Errorf("%w: %w", ErrContainer, err)
		}
	}
	return mount, nil
}

// Trusting returns h with a client that trusts the CA in caFile alone,
// which a container's certificate chains to, unless h already has a
// client.
func Trusting(h Host, caFile string) (Host, error) {
	if h.Client != nil {
		return h, nil
	}
	pem, err := os.ReadFile(caFile) //nolint:gosec // the run's own CA
	if err != nil {
		return h, fmt.Errorf("%w: %w", ErrContainer, err)
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return h, fmt.Errorf("%w: %s holds no certificate", ErrContainer, caFile)
	}
	h.Client = &http.Client{
		Timeout:   30 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}},
	}
	return h, nil
}

// tailBytes is how much of a failed command's output an error carries:
// enough for a few lines, not a whole log.
const tailBytes = 2048

// tailWriter keeps the last tailBytes of what is written to it. The zero
// value is ready to use; one command writes to it, never two at once.
type tailWriter struct{ last []byte }

func (w *tailWriter) Write(p []byte) (int, error) {
	w.last = append(w.last, p...)
	if len(w.last) > tailBytes {
		w.last = append([]byte(nil), w.last[len(w.last)-tailBytes:]...)
	}
	return len(p), nil
}

// suffix is the kept output, set off on a line of its own, or empty.
func (w *tailWriter) suffix() string {
	tail := strings.TrimSpace(string(w.last))
	if tail == "" {
		return ""
	}
	return "\n" + tail
}
