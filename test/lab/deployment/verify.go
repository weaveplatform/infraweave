package deployment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os/exec"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
)

// ErrLab identifies an invalid or unavailable Terraform-owned deployment.
var ErrLab = errors.New("terraform lab deployment")

// DockerCommand runs the Docker CLI with args and returns what it printed.
type DockerCommand func(ctx context.Context, args ...string) ([]byte, error)

// Docker runs the Docker CLI to inspect a deployment.
func Docker(ctx context.Context, args ...string) ([]byte, error) {
	output, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		return output, fmt.Errorf("%w: Docker command: %w", ErrLab, err)
	}
	return output, nil
}

func verifyLab(ctx context.Context, m *Deployment, run DockerCommand) error {
	sv := m.Services
	services := map[string]string{"postgres": sv.Postgres.Container, "objectstore": sv.ObjectStore.Container, "gitea": sv.Gitea.Container}
	if sv.Dex != nil {
		services["dex"] = sv.Dex.Container
	}
	if m.Kubernetes != nil {
		services["kubernetes"] = m.Kubernetes.Container
	}
	for service, id := range services {
		port := map[string]string{
			"postgres": "5432/tcp", "objectstore": "9000/tcp", "gitea": "3000/tcp", "dex": "5556/tcp", "kubernetes": "6443/tcp",
		}[service]
		address := map[string]string{"postgres": sv.Postgres.DSN, "objectstore": sv.ObjectStore.Endpoint, "gitea": sv.Gitea.URL}[service]
		section := sectionServices
		switch service {
		case "dex":
			address = sv.Dex.Endpoint
		case "kubernetes":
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
		if !c.State.Running || c.Config.Labels["io.infraweave.lab.owner"] != m.Owner || c.Config.Labels["io.infraweave.lab.batch"] != m.Suite ||
			c.Config.Labels["io.infraweave.lab.managed-by"] != "terraform" ||
			c.Config.Labels["io.infraweave.lab.service"] != service {
			return sectionError(section, service+" belongs to another owner or is not running")
		}
	}
	return nil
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
