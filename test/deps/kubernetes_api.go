package deps

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// HostName is the name a container dials the host by, and HostGateway
// the extra host entry that resolves it on a Linux daemon, where Docker
// Desktop resolves it already.
const (
	HostName    = "host.docker.internal"
	HostGateway = HostName + ":host-gateway"
)

// authenticationPath is where the API server reads its structured
// authentication configuration in the container.
const authenticationPath = "/etc/infraweave/authentication.json"

// KubernetesAPI is a caller's own Kubernetes control plane: k3s's server
// with no agent, so it runs no node or Pod, only the API server and its
// controllers, whose authenticators include the JWT authenticators of the
// structured authentication configuration it starts with. It dials
// HostName for the host, where an OIDC issuer such an authenticator
// discovers listens.
type KubernetesAPI struct {
	// Endpoint is the API server's https URL on the host's loopback, and
	// Port its port there; Kubeconfig is the cluster administrator's
	// kubeconfig naming Endpoint.
	Endpoint, Port string
	Kubeconfig     []byte
	c              testcontainers.Container
}

// ErrKubernetesAPI is a control plane that started without a kubeconfig
// naming its API server.
var ErrKubernetesAPI = errors.New("the Kubernetes API server's kubeconfig")

// kubernetesStarts lets one control plane start at a time: a start is the
// CPU-heavy part of its life, and scenarios that start theirs at once
// would each spend the readiness wait sharing the CPUs.
var kubernetesStarts sync.Mutex

// StartKubernetesAPI starts a control plane of ImageK3s whose API server
// authenticates with authentication, an AuthenticationConfiguration of
// apiserver.config.k8s.io, and returns once the API server is ready.
// Terminate removes it.
func StartKubernetesAPI(ctx context.Context, authentication []byte) (*KubernetesAPI, error) {
	kubernetesStarts.Lock()
	defer kubernetesStarts.Unlock()
	c, err := testcontainers.Run(ctx, ImageK3s,
		testcontainers.WithExposedPorts("6443/tcp"),
		testcontainers.WithCmd(
			"server", "--disable-agent", "--disable-helm-controller", "--disable-network-policy",
			"--disable=traefik,servicelb,metrics-server,local-storage,coredns",
			"--tls-san=127.0.0.1",
			"--kube-apiserver-arg=authentication-config="+authenticationPath,
		),
		testcontainers.WithFiles(testcontainers.ContainerFile{
			Reader: strings.NewReader(string(authentication)), ContainerFilePath: authenticationPath, FileMode: 0o644,
		}),
		testcontainers.WithHostConfigModifier(func(hc *container.HostConfig) {
			hc.ExtraHosts = append(hc.ExtraHosts, HostGateway)
		}),
		testcontainers.WithWaitStrategy(
			wait.ForExec([]string{"kubectl", "get", "--raw", "/readyz"}).WithExitCode(0).WithStartupTimeout(WaitLimit),
		),
	)
	k := &KubernetesAPI{c: c}
	if err != nil {
		return k, fmt.Errorf("the Kubernetes API server: %w", err)
	}
	port, err := c.MappedPort(ctx, "6443/tcp")
	if err != nil {
		return k, fmt.Errorf("the Kubernetes API server: %w", err)
	}
	k.Port = port.Port()
	k.Endpoint = "https://127.0.0.1:" + k.Port
	r, err := c.CopyFileFromContainer(ctx, "/etc/rancher/k3s/k3s.yaml")
	if err != nil {
		return k, fmt.Errorf("%w: %w", ErrKubernetesAPI, err)
	}
	defer r.Close()
	config, err := io.ReadAll(r)
	if err != nil {
		return k, fmt.Errorf("%w: %w", ErrKubernetesAPI, err)
	}
	if k.Kubeconfig, err = serving(config, k.Endpoint); err != nil {
		return k, err
	}
	return k, nil
}

// serving is the kubeconfig k3s wrote, which names the API server inside
// the container, naming endpoint instead.
func serving(kubeconfig []byte, endpoint string) ([]byte, error) {
	const inside = "server: https://127.0.0.1:6443"
	if strings.Count(string(kubeconfig), inside) != 1 {
		return nil, fmt.Errorf("%w: it names no one server at %s", ErrKubernetesAPI, inside)
	}
	return []byte(strings.Replace(string(kubeconfig), inside, "server: "+endpoint, 1)), nil
}

// Logs is what the control plane's container has logged so far, its API
// server's authenticators' included.
func (k *KubernetesAPI) Logs(ctx context.Context) ([]byte, error) {
	if k == nil || k.c == nil {
		return nil, nil
	}
	r, err := k.c.Logs(ctx)
	if err != nil {
		return nil, fmt.Errorf("the Kubernetes API server's logs: %w", err)
	}
	defer r.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("the Kubernetes API server's logs: %w", err)
	}
	return b, nil
}

// Terminate removes the control plane's container, if it started one.
func (k *KubernetesAPI) Terminate(ctx context.Context) error {
	if k == nil || k.c == nil {
		return nil
	}
	return k.c.Terminate(ctx) //nolint:wrapcheck // testcontainers names the container
}
