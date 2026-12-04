package deps

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"time"
)

var errBorrowedServices = errors.New("borrowed Docker services")

// BorrowedServices describes the endpoints of independently provisioned dependencies.
type BorrowedServices struct {
	PostgresContainer   string
	PostgresDSN         string
	ObjectStoreEndpoint string
	GiteaURL            string
	GiteaCAFile         string
}

func dockerLab(ctx context.Context, args ...string) ([]byte, error) {
	output, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		return output, fmt.Errorf("%w: Docker command: %w", errBorrowedServices, err)
	}
	return output, nil
}

// BorrowServices uses independently verified services in place of starting them.
// Each borrowing process owns a separate database template and fixture namespace.
func (d *Dependencies) BorrowServices(services BorrowedServices) error {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return fmt.Errorf("%w: suite namespace: %w", errBorrowedServices, err)
	}
	d.lab = &services
	d.labNamespace = hex.EncodeToString(random[:])
	d.serial.Store(int64(binary.BigEndian.Uint64(random[:]) & ((1 << 62) - 1)))
	return nil
}

func (d *Dependencies) labGitea() (*Gitea, error) {
	ca, err := os.ReadFile(d.lab.GiteaCAFile) //nolint:forbidigo // Dependencies runs from infraweave-lab without a test; reads the lab's Gitea CA, outside the module
	if err != nil {
		return nil, fmt.Errorf("%w: read Gitea CA: %w", errBorrowedServices, err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, fmt.Errorf("%w: invalid Gitea CA", errBorrowedServices)
	}
	return &Gitea{URL: d.lab.GiteaURL, CAFile: d.lab.GiteaCAFile, Client: &http.Client{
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

// WriteDeployedFixturePKI writes the deployed Docker suite's CA and key
// pair for each HTTPS service, with the TLS names used on its network.
func WriteDeployedFixturePKI(dir, dexHost string) error {
	for _, fixture := range []struct {
		service string
		names   []string
	}{
		{service: "gitea", names: []string{"gitea"}},
		{service: "dex", names: []string{dexHost}},
		{service: "server"},
	} {
		if _, err := newServerPKI(dir, fixture.service, fixture.names); err != nil {
			return fmt.Errorf("%s TLS fixture: %w", fixture.service, err)
		}
	}
	return nil
}
