package deployedserver

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	img "github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// The run directory's entries this package writes: the private inputs,
// the tenants' key files, and the server's coverage below the run's
// coverage directory.
const (
	Directory      = "server"
	KeysDirectory  = "keys"
	CoverDirectory = "server"
)

// The evidence this package publishes: the image the server ran, what
// onboarding created and what offboarding read back as absent, and the
// server's and Dex's logs after a failure.
const (
	ImageEvidence       = "server-image.json"
	OffboardingEvidence = "offboarding.json"
)

// apiPort is the server container's API port, which the root publishes on
// loopback.
const apiPort = "8080/tcp"

// The bounds of the server's waits.
const (
	// ReadyBound bounds the wait for the server's and Dex's discovery
	// documents once the server has started.
	ReadyBound = 3 * time.Minute
	// stopGrace is the server's time to shut down and write its coverage
	// before Docker kills it.
	stopGrace   = 30 * time.Second
	dockerBound = 2 * time.Minute
)

// ErrServer is returned when the deployed server cannot be started,
// onboarded or finished.
var ErrServer = errors.New("deployed server")

// Server deploys the server a deployed-server-journeys run tests against,
// as the local-docker-services infrastructure's Deployed: it builds the image, fronts the
// server with its public URL, onboards it through Dex, and offboards it
// and copies its coverage out before Down.
type Server struct {
	// Root is the repository the image is built from.
	Root string
	// Go and Docker are the executables.
	Go, Docker string
	// Runner starts them.
	Runner command.Runner
	// Environ is the environment the build starts from.
	Environ func() []string
	// ReadyBound bounds the wait for the server's readiness.
	ReadyBound time.Duration

	onboard  func(context.Context, onboard.Config, string, string, func(onboard.Record) error) (onboard.Record, error)
	offboard func(context.Context, onboard.Config, onboard.Record) (onboard.Offboarded, error)
	ready    func(context.Context, onboard.Config, time.Time) error
	bucket   func(ctx context.Context, endpoint string) error

	mu   sync.Mutex
	runs map[string]*run
}

// run is one run's server, by the run's owner.
type run struct {
	front     *front
	secrets   secrets
	config    onboard.Config
	record    onboard.Record
	container string
	onboarded bool
	finished  bool
}

var _ localdockerservices.Deployed = (*Server)(nil)

// New is the deployed server of the repository at root, built with go and
// run with the Docker CLI s names, docker by default, both started by
// command.Exec in the process's environment.
func New(s localdockerservices.Settings, root string) *Server {
	docker := s.Docker
	if docker == "" {
		docker = "docker"
	}
	return &Server{
		Root: root, Go: "go", Docker: docker, Runner: command.Exec{}, Environ: os.Environ, ReadyBound: ReadyBound,
		onboard: onboard.Onboard, offboard: onboard.Offboard, ready: onboard.WaitReady,
		bucket: func(ctx context.Context, endpoint string) error {
			store := deps.ObjectStore{Endpoint: endpoint, AccessKey: objectStoreAccessKey, SecretKey: objectStoreSecretKey}
			return store.Bucket(ctx, Bucket) //nolint:wrapcheck // names the bucket
		},
	}
}

// Prepare builds the server's image, starts its front and writes its and
// Dex's private inputs, setting the root's dex and server variables in v.
func (s *Server) Prepare(ctx context.Context, r testinfrastructure.Run, v *localdockerservices.Variables) (err error) {
	dir := filepath.Join(r.Directory, Directory)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return fmt.Errorf("%w: %w", ErrServer, err)
	}
	sec, err := newSecrets()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrServer, err)
	}
	certs := filepath.Join(r.Directory, localdockerservices.PKIDirectory)
	f, err := listen(ctx, filepath.Join(certs, pki.CertificateOf(pki.Server)), filepath.Join(certs, pki.KeyOf(pki.Server)))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrServer, err)
	}
	defer func() {
		if err != nil {
			f.close()
		}
	}()
	line(r, "building the covered server image")
	id, err := s.build(ctx, r, dir)
	if err != nil {
		return err
	}
	if err := evidence.Publish(r.Directory, ImageEvidence, map[string]any{
		"image": id, "repository": ImageRegistry + "/infraweave:" + r.Owner + "-cover", "bake_file": img.BakeFile,
		"target": img.TargetServerCover, "coverpkg": img.Module + "/...",
	}, nil); err != nil {
		return fmt.Errorf("%w: %w", ErrServer, err)
	}
	if v.Dex, v.Server, err = sec.write(dir, id, f.URL); err != nil {
		return fmt.Errorf("%w: %w", ErrServer, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs == nil {
		s.runs = map[string]*run{}
	}
	s.runs[r.Owner] = &run{front: f, secrets: sec}
	return nil
}

// Start creates the server's bucket, starts its container, fronts it,
// waits for it and Dex to answer discovery through verified TLS, and
// onboards it through Dex, writing the tenants' key files to the run's
// keys directory. It returns the manifest's platform section.
func (s *Server) Start(ctx context.Context, r testinfrastructure.Run, sv localdockerservices.Services) (deployment.Platform, error) {
	run := s.run(r.Owner)
	if run == nil || sv.Server == nil || sv.Dex == nil {
		return deployment.Platform{}, fmt.Errorf("%w: run %s prepared no server", ErrServer, r.Owner)
	}
	if err := s.bucket(ctx, sv.ObjectStore.Endpoint); err != nil {
		return deployment.Platform{}, fmt.Errorf("%w: bucket: %w", ErrServer, err)
	}
	if _, err := s.docker(ctx, "start", sv.Server.Container); err != nil {
		return deployment.Platform{}, err
	}
	run.container = sv.Server.Container
	address, err := s.port(ctx, sv.Server.Container)
	if err != nil {
		return deployment.Platform{}, err
	}
	run.front.proxy(address)
	ca := filepath.Join(r.Directory, localdockerservices.PKIDirectory, pki.CA)
	pem, err := os.ReadFile(ca) //nolint:gosec // the run's own CA
	if err != nil {
		return deployment.Platform{}, fmt.Errorf("%w: CA: %w", ErrServer, err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		return deployment.Platform{}, fmt.Errorf("%w: the run's CA holds no certificate", ErrServer)
	}
	dial, err := dialer(sv.Dex.Issuer, sv.Dex.Endpoint)
	if err != nil {
		return deployment.Platform{}, err
	}
	run.config = onboard.Config{
		Platform: onboard.Platform{PublicURL: run.front.URL, Issuer: sv.Dex.Issuer},
		Secrets:  run.secrets.Secrets, RootCAs: roots, Dial: dial,
		Progress: func(step string) { line(r, "onboarding: "+step) },
	}
	if err := s.ready(ctx, run.config, time.Now().Add(s.ReadyBound)); err != nil {
		return deployment.Platform{}, fmt.Errorf("%w: %w%s", ErrServer, err, s.exited(ctx, sv.Server.Container))
	}
	keys := filepath.Join(r.Directory, KeysDirectory)
	if err := os.Mkdir(keys, 0o700); err != nil {
		return deployment.Platform{}, fmt.Errorf("%w: %w", ErrServer, err)
	}
	run.onboarded = true
	record, err := s.onboard(ctx, run.config, r.Owner, keys, func(record onboard.Record) error {
		run.record = record
		raw, err := json.Marshal(record)
		if err != nil {
			return fmt.Errorf("onboarding journal: %w", err)
		}
		return evidence.WritePrivate(filepath.Join(r.Directory, Directory, journalFile), raw) //nolint:wrapcheck // names the file
	})
	if err != nil {
		return deployment.Platform{}, fmt.Errorf("%w: onboarding: %w", ErrServer, err)
	}
	if err := evidence.Publish(r.Directory, onboard.EvidenceFile, record.Evidence(), nil); err != nil {
		return deployment.Platform{}, fmt.Errorf("%w: %w", ErrServer, err)
	}
	line(r, "onboarded organization "+record.Evidence().Organization)
	section := record.PlatformSection(string(capabilityprofile.InfrastructureLocalDockerServices), run.front.URL, keys)
	section.CAFile = ca
	return section, nil
}

// Finish offboards the server, reading what onboarding created back as
// absent, then stops the server, which writes its coverage as it exits,
// copies the coverage into the run's coverage directory and stops the
// front. It finishes each run once; a run it did not prepare, such as
// one whose run process has gone, has nothing to finish, and its server
// goes with the root's destroy.
func (s *Server) Finish(ctx context.Context, r testinfrastructure.Run) error {
	s.mu.Lock()
	run := s.runs[r.Owner]
	finished := run == nil || run.finished
	if run != nil {
		run.finished = true
	}
	s.mu.Unlock()
	if finished {
		return nil
	}
	var err error
	if run.onboarded {
		off, oerr := s.offboard(ctx, run.config, run.record)
		if oerr != nil {
			err = fmt.Errorf("%w: offboarding: %w", ErrServer, oerr)
		}
		if perr := evidence.Publish(r.Directory, OffboardingEvidence, off, nil); perr != nil {
			err = errors.Join(err, fmt.Errorf("%w: %w", ErrServer, perr))
		}
	}
	if run.container != "" {
		err = errors.Join(err, s.coverage(ctx, r, run.container))
	}
	run.front.close()
	return err
}

// coverage stops container and moves the coverage it wrote to GOCOVERDIR
// into the run's coverage directory, failing unless both its metadata and
// its counters are there: a server that did not exit cleanly writes no
// counters.
func (s *Server) coverage(ctx context.Context, r testinfrastructure.Run, container string) error {
	if _, err := s.docker(ctx, "stop", "--time", fmt.Sprint(int(stopGrace.Seconds())), container); err != nil {
		return err
	}
	scratch, err := os.MkdirTemp(filepath.Join(r.Directory, Directory), "gocoverdir-")
	if err != nil {
		return fmt.Errorf("%w: coverage: %w", ErrServer, err)
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	if _, err := s.docker(ctx, "cp", container+":"+img.GoCoverDir+"/.", scratch); err != nil {
		return err
	}
	cover := filepath.Join(r.Directory, "coverage", CoverDirectory)
	if err := os.MkdirAll(cover, 0o750); err != nil {
		return fmt.Errorf("%w: coverage: %w", ErrServer, err)
	}
	entries, err := os.ReadDir(scratch)
	if err != nil {
		return fmt.Errorf("%w: coverage: %w", ErrServer, err)
	}
	var meta, counters int
	for _, e := range entries {
		name := e.Name()
		switch {
		case strings.HasPrefix(name, "covmeta."):
			meta++
		case strings.HasPrefix(name, "covcounters."):
			counters++
		default:
			continue
		}
		if err := os.Rename(filepath.Join(scratch, name), filepath.Join(cover, name)); err != nil {
			return fmt.Errorf("%w: coverage: %w", ErrServer, err)
		}
	}
	if meta == 0 || counters == 0 {
		return fmt.Errorf("%w: the server wrote %d coverage metadata and %d counter files; it did not exit cleanly", ErrServer, meta, counters)
	}
	line(r, fmt.Sprintf("copied the server's coverage, %d counter files, to %s", counters, cover))
	return nil
}

// Diagnostics keeps the server's and Dex's logs, with the run's secrets
// redacted, as evidence/server.log and evidence/dex.log. A container the
// run never created has no log to keep.
func (s *Server) Diagnostics(ctx context.Context, r testinfrastructure.Run) error {
	redactor := &evidence.Redactor{}
	if run := s.run(r.Owner); run != nil {
		redactor = run.secrets.redactor()
	}
	var err error
	for _, service := range []string{"server", "dex"} {
		out, lerr := s.docker(ctx, "logs", "--tail", "500", r.Owner+"-"+service)
		if lerr != nil {
			continue
		}
		err = errors.Join(err, evidence.Publish(r.Directory, service+".log", string(out), redactor))
	}
	return err //nolint:wrapcheck // evidence names the file
}

// Remove removes the images labelled with the run's owner and reads their
// absence back, then the run's private inputs and key files.
func (s *Server) Remove(ctx context.Context, r testinfrastructure.Run) error {
	if err := journal.CheckOwner(r.Owner); err != nil {
		return fmt.Errorf("%w: %w", ErrServer, err)
	}
	filter := "label=" + journal.OwnerLabel + "=" + r.Owner
	ids, err := s.images(ctx, filter)
	if err != nil {
		return err
	}
	if len(ids) > 0 {
		if _, err := s.docker(ctx, append([]string{"image", "rm", "--force"}, ids...)...); err != nil {
			return err
		}
		if ids, err = s.images(ctx, filter); err != nil {
			return err
		}
		if len(ids) > 0 {
			return fmt.Errorf("%w: images labelled %s remain: %v", ErrServer, r.Owner, ids)
		}
	}
	for _, d := range []string{Directory, KeysDirectory} {
		if err := os.RemoveAll(filepath.Join(r.Directory, d)); err != nil {
			return fmt.Errorf("%w: %w", ErrServer, err)
		}
	}
	s.mu.Lock()
	delete(s.runs, r.Owner)
	s.mu.Unlock()
	return nil
}

func (s *Server) images(ctx context.Context, filter string) ([]string, error) {
	out, err := s.docker(ctx, "image", "ls", "--quiet", "--no-trunc", "--filter", filter)
	if err != nil {
		return nil, err
	}
	return strings.Fields(string(out)), nil
}

func (s *Server) run(owner string) *run {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.runs[owner]
}

// port is the loopback address the container publishes the API port on.
func (s *Server) port(ctx context.Context, container string) (string, error) {
	out, err := s.docker(ctx, "port", container, apiPort)
	if err != nil {
		return "", err
	}
	for l := range strings.Lines(string(out)) {
		host, p, err := net.SplitHostPort(strings.TrimSpace(l))
		if ip := net.ParseIP(host); err == nil && ip != nil && ip.IsLoopback() {
			return net.JoinHostPort(host, p), nil
		}
	}
	return "", fmt.Errorf("%w: the server container publishes %s nowhere on loopback", ErrServer, apiPort)
}

// exited names a server container that is no longer running, whose logs
// Diagnostics keeps.
func (s *Server) exited(ctx context.Context, container string) string {
	out, err := s.docker(ctx, "inspect", "--format", "{{.State.Running}} {{.State.ExitCode}}", container)
	if fields := strings.Fields(string(out)); err == nil && len(fields) == 2 && fields[0] == "false" {
		return "; the server container exited " + fields[1]
	}
	return ""
}

// dialer reaches the issuer's host at Dex's loopback endpoint, and every
// other address as it is, so onboarding on the host names Dex by the
// issuer the server container resolves on the run's Docker network, and TLS
// verifies that one name on both.
func dialer(issuer, endpoint string) (func(context.Context, string, string) (net.Conn, error), error) {
	from, err := url.Parse(issuer)
	if err != nil || from.Host == "" {
		return nil, fmt.Errorf("%w: Dex's issuer is no URL", ErrServer)
	}
	to, err := url.Parse(endpoint)
	if err != nil || to.Host == "" {
		return nil, fmt.Errorf("%w: Dex's endpoint is no URL", ErrServer)
	}
	host := from.Host
	if from.Port() == "" {
		host = net.JoinHostPort(from.Hostname(), "443")
	}
	var d net.Dialer
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == host {
			address = to.Host
		}
		return d.DialContext(ctx, network, address)
	}, nil
}

func (s *Server) docker(ctx context.Context, args ...string) ([]byte, error) {
	return s.dockerBound(ctx, dockerBound, args...)
}

func (s *Server) dockerBound(ctx context.Context, bound time.Duration, args ...string) ([]byte, error) {
	var out, errOut bytes.Buffer
	if err := command.Run(ctx, s.Runner, command.Spec{Path: s.Docker, Args: args, Stdout: &out, Stderr: &errOut, Bound: bound}); err != nil {
		return nil, fmt.Errorf("%w: docker %s: %w: %s", ErrServer, args[0], err, tail(strings.TrimSpace(errOut.String())))
	}
	return out.Bytes(), nil
}

func line(r testinfrastructure.Run, message string) {
	if r.Progress != nil {
		r.Progress.Line(r.Suite.ID(), message)
	}
}
