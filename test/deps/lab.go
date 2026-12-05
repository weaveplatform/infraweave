package deps

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
)

// ErrLab identifies an invalid or unavailable Terraform-owned deployment.
var ErrLab = errors.New("terraform lab deployment")

// DockerCommand runs the Docker CLI with args and returns what it printed.
type DockerCommand func(ctx context.Context, args ...string) ([]byte, error)

func dockerLab(ctx context.Context, args ...string) ([]byte, error) {
	output, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		return output, fmt.Errorf("%w: Docker command: %w", ErrLab, err)
	}
	return output, nil
}

func verifyLab(ctx context.Context, m *Deployment, run DockerCommand) error {
	sv := m.Services
	services := map[string]string{"postgres": sv.Postgres.Container, "objectstore": sv.ObjectStore.Container, "gitea": sv.Gitea.Container}
	if m.Kubernetes != nil {
		services["kubernetes"] = m.Kubernetes.Container
	}
	for service, id := range services {
		port := map[string]string{"postgres": "5432/tcp", "objectstore": "9000/tcp", "gitea": "3000/tcp", "kubernetes": "6443/tcp"}[service]
		address := map[string]string{"postgres": sv.Postgres.DSN, "objectstore": sv.ObjectStore.Endpoint, "gitea": sv.Gitea.URL}[service]
		section := sectionServices
		if service == "kubernetes" {
			address, section = m.Kubernetes.Endpoint, sectionKubernetes
		}
		raw, err := run(ctx, "inspect", id)
		if err != nil {
			return fmt.Errorf("deployment manifest %s: %w", section, err)
		}
		var containers []container.InspectResponse
		if json.Unmarshal(raw, &containers) != nil || len(containers) != 1 {
			return sectionError(section, service+" has no single Docker container")
		}
		c := containers[0]
		if c.State == nil || c.Config == nil || c.NetworkSettings == nil {
			return sectionError(section, service+" Docker inspection is incomplete")
		}
		endpoint, err := url.Parse(address)
		if err != nil {
			return sectionError(section, service+" endpoint is invalid")
		}
		bindings := c.NetworkSettings.Ports[network.MustParsePort(port)]
		if len(bindings) != 1 || bindings[0].HostPort != endpoint.Port() || !bindings[0].HostIP.IsLoopback() || bindings[0].HostIP.String() != endpoint.Hostname() {
			return sectionError(section, service+" endpoint does not belong to the owned service")
		}
		if !c.State.Running || c.Config.Labels["io.infraweave.lab.owner"] != m.Owner || c.Config.Labels["io.infraweave.lab.suite"] != m.Suite ||
			c.Config.Labels["io.infraweave.lab.managed-by"] != "terraform" ||
			c.Config.Labels["io.infraweave.lab.service"] != service {
			return sectionError(section, service+" belongs to another owner or is not running")
		}
	}
	return nil
}

// UseLab verifies a Terraform-owned deployment before borrowing its dependencies.
// Close removes only this suite's databases; Terraform retains sole ownership
// of containers, volumes and the network. Each process gets a namespace so
// capture replays and independent test binaries cannot share fixture names.
func (d *Dependencies) UseLab(ctx context.Context, file string) error {
	m, err := ReadDeployment(file)
	if err != nil {
		return err
	}
	return d.useLab(ctx, m, dockerLab)
}

// VerifyDeployment checks, provisioning nothing, that the deployment m
// names is the one its owner runs: each container is running, labelled
// with m's owner, suite and service, and publishes the port its endpoint
// names on loopback. A cluster's kubeconfig must then reach /readyz and
// find one Ready node and the namespace annotated with the owner. docker
// runs the Docker CLI.
func VerifyDeployment(ctx context.Context, m *Deployment, docker DockerCommand) error {
	if err := verifyLab(ctx, m, docker); err != nil {
		return err
	}
	if m.Kubernetes != nil {
		cluster, err := labKubernetesClient(m)
		if err != nil {
			return err
		}
		if err := cluster.Ready(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (d *Dependencies) useLab(ctx context.Context, m *Deployment, run DockerCommand) error {
	if err := VerifyDeployment(ctx, m, run); err != nil {
		return err
	}
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return fmt.Errorf("%w: suite namespace: %w", ErrLab, err)
	}
	d.lab = m
	d.labNamespace = hex.EncodeToString(random[:])
	d.serial.Store(int64(binary.BigEndian.Uint64(random[:]) & ((1 << 62) - 1)))
	return nil
}

func (d *Dependencies) labGitea() (*Gitea, error) {
	ca, err := os.ReadFile(d.lab.Services.Gitea.CAFile) //nolint:forbidigo // Dependencies runs from infraweave-lab without a test; reads the lab's Gitea CA, outside the module
	if err != nil {
		return nil, fmt.Errorf("%w: read Gitea CA: %w", ErrLab, err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, fmt.Errorf("%w: invalid Gitea CA", ErrLab)
	}
	return &Gitea{URL: d.lab.Services.Gitea.URL, CAFile: d.lab.Services.Gitea.CAFile, Client: &http.Client{
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, ForceAttemptHTTP2: true}, Timeout: 30 * time.Second,
	}}, nil
}

// WriteFixturePKI writes the CA, the server certificate it signs and the
// server's key that the harness's Gitea serves with, as gitea-ca.pem,
// gitea-cert.pem and gitea-key.pem in dir, each readable by its owner
// alone.
func WriteFixturePKI(dir string) error {
	_, err := newGiteaPKI(dir)
	return err
}
