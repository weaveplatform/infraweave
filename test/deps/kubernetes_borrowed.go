package deps

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

// Kubernetes is a borrowed one-node cluster. No method provisions
// infrastructure or substitutes a cluster when its connection fails.
type Kubernetes struct {
	Endpoint   string
	Namespace  string
	Kubeconfig string
	// Container is the Docker container of the cluster's one node, and
	// Network the Docker network the node shares with the other borrowed
	// services.
	Container string
	Network   string
	client    *http.Client
}

// HTTPClient reuses the verified CA/client identity and redirect policy for
// application-resource acceptance. It copies the client so a caller cannot
// alter the shared readiness client's settings.
func (k *Kubernetes) HTTPClient() *http.Client {
	return &http.Client{Transport: k.client.Transport, CheckRedirect: k.client.CheckRedirect, Timeout: k.client.Timeout}
}

// Kubernetes connects to the borrowed cluster and proves it Ready, or
// fails; it never creates a replacement for a cluster nobody lent.
func (d *Dependencies) Kubernetes(ctx context.Context) (*Kubernetes, error) {
	if d.borrowed == nil || d.borrowed.Kubernetes == nil {
		return nil, fmt.Errorf("%w: no Kubernetes cluster was borrowed", ErrBorrowed)
	}
	cluster, err := ConnectKubernetes(*d.borrowed.Kubernetes)
	if err != nil {
		return nil, err
	}
	if err := cluster.Ready(ctx); err != nil {
		return nil, err
	}
	return cluster, nil
}

// ConnectKubernetes reads c's kubeconfig, which must name c's endpoint and
// namespace in its one context and authenticate with a client certificate
// alone, and returns a client that trusts only the CA it names and follows
// no redirect. It makes no request.
func ConnectKubernetes(c BorrowedCluster) (*Kubernetes, error) {
	f, err := os.Open(c.Kubeconfig) //nolint:forbidigo // runs from infraweave-lab without a test; reads the borrowed cluster's kubeconfig, outside the module
	if err != nil {
		return nil, fmt.Errorf("%w: read private Kubernetes configuration", ErrBorrowed)
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (64<<10)+1))
	if err != nil || len(data) > 64<<10 {
		return nil, fmt.Errorf("%w: Kubernetes configuration exceeds its bound", ErrBorrowed)
	}
	defer clear(data)
	var config struct {
		Clusters []struct {
			Name    string `json:"name"`
			Cluster struct {
				Server   string `json:"server"`
				CA       string `json:"certificate-authority-data"` //nolint:tagliatelle // Kubernetes kubeconfig field
				Insecure bool   `json:"insecure-skip-tls-verify"`   //nolint:tagliatelle // Kubernetes kubeconfig field
			} `json:"cluster"`
		} `json:"clusters"`
		Users []struct {
			Name string `json:"name"`
			User struct {
				Certificate  string          `json:"client-certificate-data"` //nolint:tagliatelle // Kubernetes kubeconfig field
				Key          string          `json:"client-key-data"`         //nolint:tagliatelle // Kubernetes kubeconfig field
				Exec         json.RawMessage `json:"exec"`
				AuthProvider json.RawMessage `json:"auth-provider"` //nolint:tagliatelle // Kubernetes kubeconfig field
				Token        string          `json:"token"`
			} `json:"user"`
		} `json:"users"`
		Contexts []struct {
			Name    string `json:"name"`
			Context struct {
				Cluster   string `json:"cluster"`
				User      string `json:"user"`
				Namespace string `json:"namespace"`
			} `json:"context"`
		} `json:"contexts"`
		CurrentContext string `json:"current-context"` //nolint:tagliatelle // Kubernetes kubeconfig field
	}
	if json.Unmarshal(data, &config) != nil || len(config.Clusters) != 1 || len(config.Users) != 1 || len(config.Contexts) != 1 {
		return nil, fmt.Errorf("%w: invalid Kubernetes configuration", ErrBorrowed)
	}
	cl, u, selected := config.Clusters[0], config.Users[0], config.Contexts[0]
	if cl.Cluster.Server != c.Endpoint || cl.Cluster.Insecure || selected.Name != config.CurrentContext ||
		selected.Context.Cluster != cl.Name || selected.Context.User != u.Name || selected.Context.Namespace != c.Namespace ||
		len(u.User.Exec) != 0 || len(u.User.AuthProvider) != 0 || u.User.Token != "" {
		return nil, fmt.Errorf("%w: Kubernetes configuration identity or authentication", ErrBorrowed)
	}
	ca, caErr := base64.StdEncoding.DecodeString(cl.Cluster.CA)
	cert, certErr := base64.StdEncoding.DecodeString(u.User.Certificate)
	key, keyErr := base64.StdEncoding.DecodeString(u.User.Key)
	defer clear(key)
	roots := x509.NewCertPool()
	if caErr != nil || certErr != nil || keyErr != nil || !roots.AppendCertsFromPEM(ca) {
		return nil, fmt.Errorf("%w: Kubernetes certificate encoding", ErrBorrowed)
	}
	pair, err := tls.X509KeyPair(cert, key)
	if err != nil {
		return nil, fmt.Errorf("%w: Kubernetes client certificate", ErrBorrowed)
	}
	return &Kubernetes{
		Endpoint: c.Endpoint, Namespace: c.Namespace, Kubeconfig: c.Kubeconfig,
		Container: c.Container, Network: c.Network, client: &http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{
				TLSClientConfig:   &tls.Config{RootCAs: roots, Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12},
				DisableKeepAlives: true,
			},
		},
	}, nil
}

// Ready proves the real API, one Ready node and the borrowed namespace.
// TLS failures and missing resources fail before any application scenario
// starts.
func (k *Kubernetes) Ready(ctx context.Context) error {
	if err := k.Get(ctx, "/readyz", nil); err != nil {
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
	if err := k.Get(ctx, "/api/v1/nodes", &nodes); err != nil {
		return err
	}
	ready := false
	if len(nodes.Items) == 1 {
		for _, c := range nodes.Items[0].Status.Conditions {
			ready = ready || c.Type == "Ready" && c.Status == "True"
		}
	}
	if !ready {
		return fmt.Errorf("%w: Kubernetes node is not Ready", ErrBorrowed)
	}
	var namespace struct {
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
	}
	if err := k.Get(ctx, "/api/v1/namespaces/"+k.Namespace, &namespace); err != nil {
		return err
	}
	if namespace.Metadata.Name != k.Namespace {
		return fmt.Errorf("%w: Kubernetes namespace %s", ErrBorrowed, k.Namespace)
	}
	return nil
}

// Get reads the API's answer at path, which must be 200 and at most 1 MiB,
// into target, or only checks it when target is nil.
func (k *Kubernetes) Get(ctx context.Context, path string, target any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.Endpoint+path, nil)
	if err != nil {
		return fmt.Errorf("%w: Kubernetes readiness request", ErrBorrowed)
	}
	resp, err := k.client.Do(req)
	if err != nil {
		return fmt.Errorf("%w: Kubernetes API is unreachable or TLS refused", ErrBorrowed)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%w: Kubernetes API readiness status %d", ErrBorrowed, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, (1<<20)+1))
	if err != nil || len(data) > 1<<20 {
		return fmt.Errorf("%w: Kubernetes readiness response bound", ErrBorrowed)
	}
	if target != nil && json.Unmarshal(data, target) != nil {
		return fmt.Errorf("%w: Kubernetes readiness response", ErrBorrowed)
	}
	return nil
}
