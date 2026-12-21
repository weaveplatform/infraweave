package deployment

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"

	"github.com/weaveplatform/infraweave/test/deps"
)

// The labels the services root puts on every container it creates and the
// annotation it puts on the cluster namespace it owns.
const (
	labelOwner             = "io.infraweave.lab.owner"
	labelCapabilityProfile = "io.infraweave.lab.capability-profile"
	labelManagedBy         = "io.infraweave.lab.managed-by"
	labelService           = "io.infraweave.lab.service"
)

// DockerCommand runs the Docker CLI with args and returns what it printed.
type DockerCommand func(ctx context.Context, args ...string) ([]byte, error)

// Docker runs the docker executable on the PATH.
func Docker(ctx context.Context, args ...string) ([]byte, error) {
	output, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		return output, fmt.Errorf("%w: Docker command: %w", ErrManifest, err)
	}
	return output, nil
}

// Verify checks, provisioning nothing, that the deployment m names is the
// one its owner runs: each container is running, labelled with m's owner,
// the capability profile its services name, which every capability profile
// of the run borrows them under, its service and as Terraform's, and
// publishes the port its
// endpoint names on loopback. A cluster's kubeconfig must then reach
// /readyz and find one Ready node and the namespace annotated with the
// owner. docker runs the Docker CLI.
func Verify(ctx context.Context, m *Manifest, docker DockerCommand) error {
	if err := verifyServices(ctx, m, docker); err != nil {
		return err
	}
	if m.Kubernetes == nil {
		return nil
	}
	cluster, err := deps.ConnectKubernetes(*m.Borrowed().Kubernetes)
	if err != nil {
		return fmt.Errorf("%w: deployment manifest %s: %w", ErrManifest, sectionKubernetes, err)
	}
	if err := cluster.Ready(ctx); err != nil {
		return fmt.Errorf("%w: deployment manifest %s: %w", ErrManifest, sectionKubernetes, err)
	}
	var namespace struct {
		Metadata struct {
			Annotations map[string]string `json:"annotations"`
		} `json:"metadata"`
	}
	if err := cluster.Get(ctx, "/api/v1/namespaces/"+cluster.Namespace, &namespace); err != nil {
		return fmt.Errorf("%w: deployment manifest %s: %w", ErrManifest, sectionKubernetes, err)
	}
	if namespace.Metadata.Annotations[labelOwner] != m.Owner {
		return sectionError(sectionKubernetes, "namespace belongs to another owner")
	}
	return nil
}

func verifyServices(ctx context.Context, m *Manifest, run DockerCommand) error {
	sv := m.Services
	services := map[string]string{"postgres": sv.Postgres.Container, "objectstore": sv.ObjectStore.Container, "gitea": sv.Gitea.Container}
	addresses := map[string]string{"postgres": sv.Postgres.DSN, "objectstore": sv.ObjectStore.Endpoint, "gitea": sv.Gitea.URL}
	if sv.Dex != nil {
		services["dex"], addresses["dex"] = sv.Dex.Container, sv.Dex.Endpoint
	}
	if m.Kubernetes != nil {
		services["kubernetes"] = m.Kubernetes.Container
	}
	for service, id := range services {
		port := map[string]string{"postgres": "5432/tcp", "objectstore": "9000/tcp", "gitea": "3000/tcp", "dex": "5556/tcp", "kubernetes": "6443/tcp"}[service]
		address := addresses[service]
		section := sectionServices
		if service == "kubernetes" {
			address, section = m.Kubernetes.Endpoint, sectionKubernetes
		}
		raw, err := run(ctx, "inspect", id)
		if err != nil {
			return fmt.Errorf("%w: deployment manifest %s: %w", ErrManifest, section, err)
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
		if !c.State.Running || c.Config.Labels[labelOwner] != m.Owner || c.Config.Labels[labelCapabilityProfile] != sv.CapabilityProfile ||
			c.Config.Labels[labelManagedBy] != "terraform" || c.Config.Labels[labelService] != service {
			return sectionError(section, service+" belongs to another owner or is not running")
		}
	}
	return nil
}

// Borrowed is what Dependencies borrows of m: its Docker services and, for
// a cluster run, the cluster on the Docker network its owner names.
func (m *Manifest) Borrowed() deps.Borrowed {
	sv := m.Services
	b := deps.Borrowed{
		PostgresContainer: sv.Postgres.Container, PostgresDSN: sv.Postgres.DSN,
		ObjectStoreEndpoint: sv.ObjectStore.Endpoint,
		GiteaURL:            sv.Gitea.URL, GiteaCAFile: sv.Gitea.CAFile,
	}
	if k := m.Kubernetes; k != nil {
		b.Kubernetes = &deps.BorrowedCluster{
			Endpoint: k.Endpoint, Namespace: k.Namespace, Kubeconfig: k.Kubeconfig,
			Container: k.Container, Network: m.Owner,
		}
	}
	return b
}

// Borrow reads the manifest file, verifies it with Verify through the
// Docker CLI on the PATH and lends its services to d, which starts no
// replacement for any of them.
func Borrow(ctx context.Context, d *deps.Dependencies, file string) (*Manifest, error) {
	return borrow(ctx, d, file, Docker)
}

func borrow(ctx context.Context, d *deps.Dependencies, file string, docker DockerCommand) (*Manifest, error) {
	m, err := Read(file)
	if err != nil {
		return nil, err
	}
	if err := Verify(ctx, m, docker); err != nil {
		return nil, err
	}
	if err := d.Borrow(m.Borrowed()); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrManifest, err)
	}
	return m, nil
}
