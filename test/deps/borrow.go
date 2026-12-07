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

// ErrBorrowed identifies a borrowed dependency that is missing or that
// Dependencies cannot use.
var ErrBorrowed = errors.New("borrowed dependency")

// Borrowed are services a caller runs and has verified, which Dependencies
// uses in place of the containers it would start.
type Borrowed struct {
	// PostgresContainer is the Docker container psql runs in, and
	// PostgresDSN the loopback DSN of its infraweave database.
	PostgresContainer, PostgresDSN string
	// ObjectStoreEndpoint is the object store's HTTP endpoint.
	ObjectStoreEndpoint string
	// GiteaURL is Gitea's HTTPS URL and GiteaCAFile the file of the CA
	// that issued its certificate.
	GiteaURL, GiteaCAFile string
	// Kubernetes is the one-node cluster Kubernetes connects to, or nil.
	Kubernetes *BorrowedCluster
}

// BorrowedCluster is a one-node cluster: its API endpoint, the namespace
// the borrower owns, a private kubeconfig whose one context names both,
// the Docker container of its node and the Docker network the node shares
// with the other services.
type BorrowedCluster struct {
	Endpoint, Namespace, Kubeconfig string
	Container, Network              string
}

// Borrow makes d use b's services. Close then removes only the databases d
// created in them; the services' owner keeps sole ownership of their
// containers, volumes and network. Each borrowing process gets a fixture
// namespace of its own, so capture replays and independent test binaries
// never share a database template or fixture name.
func (d *Dependencies) Borrow(b Borrowed) error {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return fmt.Errorf("%w: fixture namespace: %w", ErrBorrowed, err)
	}
	d.borrowed = &b
	d.namespace = hex.EncodeToString(random[:])
	d.serial.Store(int64(binary.BigEndian.Uint64(random[:]) & ((1 << 62) - 1)))
	return nil
}

func dockerExec(ctx context.Context, args ...string) ([]byte, error) {
	output, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err != nil {
		return output, fmt.Errorf("docker %s: %w", args[0], err)
	}
	return output, nil
}

func (d *Dependencies) borrowedGitea() (*Gitea, error) {
	ca, err := os.ReadFile(d.borrowed.GiteaCAFile) //nolint:forbidigo // Dependencies runs from infraweave-lab without a test; reads the borrowed Gitea's CA, outside the module
	if err != nil {
		return nil, fmt.Errorf("%w: read Gitea CA: %w", ErrBorrowed, err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return nil, fmt.Errorf("%w: invalid Gitea CA", ErrBorrowed)
	}
	return &Gitea{URL: d.borrowed.GiteaURL, CAFile: d.borrowed.GiteaCAFile, Client: &http.Client{
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, ForceAttemptHTTP2: true}, Timeout: 30 * time.Second,
	}}, nil
}

// WriteFixturePKI writes the CA, the server certificate it signs and the
// server's key that the harness's Gitea serves with, as gitea-ca.pem,
// gitea-cert.pem and gitea-key.pem in dir, and for each of services a
// server certificate and key the same CA signs, as <service>-cert.pem and
// <service>-key.pem, each readable by its owner alone. Every certificate
// names the loopback addresses and its service's network alias, gitea
// for Gitea's.
func WriteFixturePKI(dir string, services ...string) error {
	_, err := newGiteaPKI(dir, services...)
	return err
}
