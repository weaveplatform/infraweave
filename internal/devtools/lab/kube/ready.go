package kube

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

// The bounds of a local cluster's readiness.
const (
	ReadyBound    = 180 * time.Second
	ReadyInterval = 500 * time.Millisecond
	// KubeconfigLimit is the largest kubeconfig the cluster may export.
	KubeconfigLimit = 64 * 1024
	// inspectTimeout bounds docker inspect, exportTimeout the kubeconfig
	// export and probeTimeout each API request.
	inspectTimeout = 60 * time.Second
	exportTimeout  = 5 * time.Second
	probeTimeout   = 3 * time.Second
	// responseLimit bounds an API response the probes decode.
	responseLimit = 4 << 20
	// logLines is how much of its log a cluster that is not ready reports.
	logLines = "40"
)

// PKIDirectory is the private directory below a run's directory that
// holds the cluster's exported CA and client identity.
const PKIDirectory = "pki"

var (
	// ErrContainerOwner is returned for a cluster container whose labels
	// name another owner, capability profile, manager or service.
	ErrContainerOwner = errors.New("Kubernetes container ownership mismatch; refusing credential export") //nolint:staticcheck,revive // the message names Kubernetes
	// ErrInspection is returned for a docker inspect that does not describe
	// one container.
	ErrInspection = errors.New("Kubernetes container inspection is incomplete") //nolint:staticcheck,revive // the message names Kubernetes
	// ErrNamespaceOwner is returned for a namespace annotated with another
	// owner; it is not retried.
	ErrNamespaceOwner = errors.New("Kubernetes namespace ownership mismatch") //nolint:staticcheck,revive // the message names Kubernetes
	// ErrIncomplete is returned for exported credentials missing a field
	// the probes need.
	ErrIncomplete = errors.New("Kubernetes bootstrap credentials are incomplete") //nolint:staticcheck,revive // the message names Kubernetes
	// ErrOversized is returned for an exported kubeconfig over
	// KubeconfigLimit; it is not retried.
	ErrOversized = errors.New("Kubernetes kubeconfig exceeds 64 KiB") //nolint:staticcheck,revive // the message names Kubernetes
	// ErrNotReady is returned for a cluster not ready within its bound.
	ErrNotReady = errors.New("Terraform Kubernetes did not become ready") //nolint:staticcheck,revive // the message names Terraform
	// errProbe is a probe that found the cluster not yet ready.
	errProbe = errors.New("kubernetes probe")
)

// Local is the kubernetes section of a local platform's deployment
// manifest: the k3s container, its API and the run's namespace.
type Local struct {
	Container string `json:"container"`
	Endpoint  string `json:"endpoint"`
	Namespace string `json:"namespace"`
	// Kubeconfig is where the kubeconfig the gherkin feature scenarios use is written.
	Kubeconfig string `json:"kubeconfig"`
}

// Certificates are the exported cluster CA and client identity, decoded.
type Certificates struct {
	CA, Cert, Key []byte
}

// Readiness waits for a local cluster the run owns to serve its API.
type Readiness struct {
	// The run's owner and capability profile ID, which the container's
	// labels and the namespace's annotation must name.
	Owner, Suite string
	Cluster      Local
	// Directory is the run's directory; the exported identity goes
	// to its PKIDirectory, which must exist.
	Directory string
	// Docker is the executable; empty is docker on PATH.
	Docker string
	// Runner starts docker; nil is command.Exec.
	Runner command.Runner
	// Bound and Interval bound the wait and space its attempts; zero is
	// ReadyBound and ReadyInterval.
	Bound, Interval time.Duration
}

// Wait checks that the cluster container carries the run's owner labels,
// then, until the bound, exports the cluster's kubeconfig, writes its CA
// and client identity as private files and probes the API with them:
// /readyz, one Ready node, and the namespace annotated with the run's
// owner. A probe follows no redirect, so no other endpoint receives the
// client identity. Only then does it write the kubeconfig, pointed at the
// manifest's endpoint and namespace. An oversized kubeconfig or a
// namespace of another owner fails at once; anything else is retried, and
// a wait that reaches its bound names the check that last failed.
func (r *Readiness) Wait(ctx context.Context) error {
	if err := r.checkContainer(ctx); err != nil {
		return err
	}
	bound, interval := r.Bound, r.Interval
	if bound <= 0 {
		bound = ReadyBound
	}
	if interval <= 0 {
		interval = ReadyInterval
	}
	deadline := time.Now().Add(bound)
	for {
		err := r.attempt(ctx)
		if err == nil || errors.Is(err, ErrOversized) || errors.Is(err, ErrNamespaceOwner) {
			return err
		}
		if ctx.Err() != nil {
			return fmt.Errorf("kubernetes readiness: %w", context.Cause(ctx))
		}
		if !time.Now().Before(deadline) {
			return fmt.Errorf("%w within %s; the last check failed: %w%s", ErrNotReady, seconds(bound), err, r.logs(ctx))
		}
		if err := sleep(ctx, interval); err != nil {
			return fmt.Errorf("kubernetes readiness: %w", err)
		}
	}
}

func (r *Readiness) docker(ctx context.Context, bound time.Duration, args ...string) ([]byte, error) {
	path, runner := r.command()
	var stdout, stderr bytes.Buffer
	err := command.Run(ctx, runner, command.Spec{Path: path, Args: args, Stdout: &stdout, Stderr: &stderr, Bound: bound, Label: "docker " + args[0]})
	if err != nil {
		if said := strings.TrimSpace(stderr.String()); said != "" {
			return nil, fmt.Errorf("docker %s: %w: %s", args[0], err, said)
		}
		return nil, fmt.Errorf("docker %s: %w", args[0], err)
	}
	return stdout.Bytes(), nil
}

// logs is the end of the cluster container's own log, set off on lines of its
// own, or why it cannot be read: k3s logs why it does not start, while the
// checks only see that it does not answer.
func (r *Readiness) logs(ctx context.Context) string {
	// k3s writes its log to standard error, which docker logs keeps apart.
	var out bytes.Buffer
	path, runner := r.command()
	err := command.Run(ctx, runner, command.Spec{
		Path: path, Args: []string{"logs", "--tail", logLines, r.Cluster.Container},
		Stdout: &out, Stderr: &out, Bound: inspectTimeout, Label: "docker logs",
	})
	if err != nil {
		return fmt.Sprintf("\nthe cluster's log cannot be read: %v", err)
	}
	return "\nthe cluster's log ends:\n" + strings.TrimSpace(out.String())
}

// command is the docker executable and the runner that starts it.
func (r *Readiness) command() (string, command.Runner) {
	path, runner := r.Docker, r.Runner
	if path == "" {
		path = "docker"
	}
	if runner == nil {
		runner = command.Exec{}
	}
	return path, runner
}

// checkContainer refuses a container that is not the run's own cluster.
func (r *Readiness) checkContainer(ctx context.Context) error {
	raw, err := r.docker(ctx, inspectTimeout, "inspect", r.Cluster.Container)
	if err != nil {
		return err
	}
	var inspected []struct {
		Config struct {
			Labels map[string]string `json:"Labels"` //nolint:tagliatelle // docker inspect's key
		} `json:"Config"` //nolint:tagliatelle // docker inspect's key
	}
	if err := json.Unmarshal(raw, &inspected); err != nil {
		return fmt.Errorf("%w: %w", ErrInspection, err)
	}
	if len(inspected) != 1 {
		return ErrInspection
	}
	labels := inspected[0].Config.Labels
	for key, want := range map[string]string{
		journal.OwnerLabel: r.Owner, journal.CapabilityProfileLabel: r.Suite,
		"io.infraweave.lab.managed-by": "terraform", "io.infraweave.lab.service": "kubernetes",
	} {
		if got, ok := labels[key]; !ok || got != want {
			return ErrContainerOwner
		}
	}
	return nil
}

// attempt is one export and probe of the cluster.
func (r *Readiness) attempt(ctx context.Context) error {
	raw, err := r.docker(ctx, exportTimeout, "exec", r.Cluster.Container, "kubectl", "config", "view", "--raw", "-o", "json")
	if err != nil {
		return err
	}
	config, certs, err := Credentials(raw, r.Cluster)
	if err != nil {
		return err
	}
	pki := filepath.Join(r.Directory, PKIDirectory)
	for name, value := range map[string][]byte{"ca": certs.CA, "cert": certs.Cert, "key": certs.Key} {
		if err := evidence.WritePrivate(filepath.Join(pki, "kubernetes-"+name+".pem"), value); err != nil {
			return fmt.Errorf("kubernetes identity: %w", err)
		}
	}
	client, err := probeClient(certs)
	if err != nil {
		return err
	}
	defer client.CloseIdleConnections()
	if _, err := r.get(ctx, client, "/readyz", true); err != nil {
		return err
	}
	var nodes struct {
		Items []struct {
			Status struct {
				Conditions []struct {
					Type   string `json:"type"`
					Status string `json:"status"`
				} `json:"conditions"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := r.getJSON(ctx, client, "/api/v1/nodes", &nodes); err != nil {
		return err
	}
	ready := false
	if len(nodes.Items) == 1 {
		for _, c := range nodes.Items[0].Status.Conditions {
			ready = ready || c.Type == "Ready" && c.Status == "True"
		}
	}
	if !ready {
		return fmt.Errorf("%w: Kubernetes node is not Ready", errProbe)
	}
	var namespace struct {
		Metadata struct {
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
	}
	if err := r.getJSON(ctx, client, "/api/v1/namespaces/"+r.Cluster.Namespace, &namespace); err != nil {
		return err
	}
	if namespace.Metadata.Annotations[journal.OwnerLabel] != r.Owner {
		return ErrNamespaceOwner
	}
	if err := journal.WriteJSON(r.Cluster.Kubeconfig, config); err != nil {
		return fmt.Errorf("kubeconfig: %w", err)
	}
	return nil
}

// probeClient trusts only the exported CA, presents the exported client
// identity and follows no redirect.
func probeClient(certs *Certificates) (*http.Client, error) {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certs.CA) {
		return nil, fmt.Errorf("%w: the cluster CA is not a PEM certificate", errProbe)
	}
	identity, err := tls.X509KeyPair(certs.Cert, certs.Key)
	if err != nil {
		return nil, fmt.Errorf("%w: the client identity: %w", errProbe, err)
	}
	return &http.Client{
		Timeout: probeTimeout,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{
			RootCAs: roots, Certificates: []tls.Certificate{identity}, MinVersion: tls.VersionTLS12,
		}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// get reads path from the cluster's API: a 200 when exact is set, else any
// 2xx. A redirect is a refusal.
func (r *Readiness) get(ctx context.Context, client *http.Client, path string, exact bool) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, r.Cluster.Endpoint+path, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errProbe, err)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errProbe, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if exact && resp.StatusCode != http.StatusOK || resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("%w: %s answered %s", errProbe, path, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, responseLimit))
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", errProbe, path, err)
	}
	return body, nil
}

func (r *Readiness) getJSON(ctx context.Context, client *http.Client, path string, out any) error {
	body, err := r.get(ctx, client, path, false)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("%w: %s: %w", errProbe, path, err)
	}
	return nil
}

// Credentials validates the kubeconfig a local cluster exports, before
// any of it is written: its first cluster, user and context must be named,
// the context must name them and be current, and the CA and client
// identity must be nonempty base64. It returns the kubeconfig pointed at
// cluster's endpoint and namespace, and the decoded identity. A kubeconfig
// over KubeconfigLimit is ErrOversized, any other shortfall ErrIncomplete;
// a cluster still starting exports an empty one.
func Credentials(raw []byte, cluster Local) (map[string]any, *Certificates, error) {
	if len(raw) > KubeconfigLimit {
		return nil, nil, ErrOversized
	}
	var doc any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrIncomplete, err)
	}
	config, ok := doc.(map[string]any)
	if !ok {
		return nil, nil, ErrIncomplete
	}
	first := func(collection, field string) (map[string]any, string, bool) {
		entries, ok := config[collection].([]any)
		if !ok || len(entries) == 0 {
			return nil, "", false
		}
		entry, ok := entries[0].(map[string]any)
		if !ok {
			return nil, "", false
		}
		value, ok := entry[field].(map[string]any)
		if !ok {
			return nil, "", false
		}
		name, _ := entry["name"].(string)
		return value, name, true
	}
	connection, clusterName, ok1 := first("clusters", "cluster")
	identity, userName, ok2 := first("users", "user")
	context, contextName, ok3 := first("contexts", "context")
	if !ok1 || !ok2 || !ok3 || clusterName == "" || userName == "" || contextName == "" {
		return nil, nil, ErrIncomplete
	}
	if !equalString(context["cluster"], clusterName) || !equalString(context["user"], userName) ||
		!equalString(config["current-context"], contextName) {
		return nil, nil, ErrIncomplete
	}
	var decoded [3][]byte
	for i, value := range []any{
		connection["certificate-authority-data"], identity["client-certificate-data"], identity["client-key-data"],
	} {
		s, ok := value.(string)
		if !ok || s == "" || strings.ContainsAny(s, "\r\n") {
			return nil, nil, ErrIncomplete
		}
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil || len(b) == 0 {
			return nil, nil, ErrIncomplete
		}
		decoded[i] = b
	}
	connection["server"] = cluster.Endpoint
	context["namespace"] = cluster.Namespace
	return config, &Certificates{CA: decoded[0], Cert: decoded[1], Key: decoded[2]}, nil
}

func equalString(value any, want string) bool {
	s, ok := value.(string)
	return ok && s == want
}
