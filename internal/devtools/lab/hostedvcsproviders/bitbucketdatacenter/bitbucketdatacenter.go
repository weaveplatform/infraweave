package bitbucketdatacenter

import (
	"context"
	"crypto/fips140"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"software.sslmate.com/src/go-pkcs12"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/test/deps"
)

// EnvLicense is the variable that holds the Data Center licence.
const EnvLicense = "LAB_BITBUCKET_DATA_CENTER_LICENSE"

// Host is where the container serves Bitbucket: its base URL, which its
// certificate names and its clone URLs carry.
const Host = "https://localhost:7990"

// Project is the key of the project the root makes.
const Project = "LAB"

// The container's start: with no search server, Bitbucket's first start
// takes a few minutes before /status answers RUNNING.
const (
	readyBound    = 10 * time.Minute
	readyInterval = 5 * time.Second
)

// The files Start keeps in the provider's directory.
const (
	pkiDirectory = "bitbucket-pki"
	bundleFile   = "bitbucket-bundle.pem"
	keystoreFile = "lab.p12"
	secretsFile  = "bitbucket.json"
)

// ErrStart is returned for a container that does not start.
var ErrStart = errors.New("bitbucket Data Center did not start")

// Provider is Bitbucket Data Center in a container the run starts with
// the licence EnvLicense holds. It serves Host under a certificate the run issues,
// with a system administrator whose password the run makes, and its hooks
// reach the run over the Docker bridge. It is the one provider without a
// hosted service, so vcs-provider-integration lists it as optional.
type Provider struct {
	// Image is the container's image; empty is test/deps' pin.
	Image string
	// Host is where Bitbucket answers the runner; empty is Host.
	Host string
}

var (
	_ hostedvcsproviders.Provider = Provider{}
	_ hostedvcsproviders.Bridged  = Provider{}
)

// Spec is Bitbucket Data Center's.
func (Provider) Spec() hostedvcsproviders.Spec {
	return hostedvcsproviders.Spec{
		Name: "bitbucket-data-center", Adapter: "bitbucketdc", Test: "TestE2EBitbucketDataCenterSourceContract", Delivery: hostedvcsproviders.Bridge,
		Prerequisites: []hostedvcsproviders.Prerequisite{{Env: EnvLicense, Setting: "VCS_BITBUCKET_DATA_CENTER_LICENSE", Secret: true}},
	}
}

func (p Provider) host() string {
	if p.Host != "" {
		return p.Host
	}
	return Host
}

func (p Provider) image() string {
	if p.Image != "" {
		return p.Image
	}
	return deps.ImageBitbucketDC
}

// Container is the run's Bitbucket container.
func (Provider) Container(h hostedvcsproviders.Host) string {
	return hostedvcsproviders.ContainerName(h.Owner, "bitbucket-data-center")
}

// Check checks nothing beyond the licence: the Docker services'
// preflight checks Docker.
func (Provider) Check(context.Context, hostedvcsproviders.Host) error { return nil }

func ca(h hostedvcsproviders.Host) string { return filepath.Join(h.Directory, pkiDirectory, pki.CA) }

// secrets are the values Start makes.
type secrets struct {
	Password string `json:"password"`
	Keystore string `json:"keystore"`
}

// Start issues the run's certificate as the PKCS #12 keystore Bitbucket
// serves, starts the container with the licence and a system
// administrator, and waits for /status to answer RUNNING.
func (p Provider) Start(ctx context.Context, h hostedvcsproviders.Host) error {
	if err := pki.Issue(filepath.Join(h.Directory, pkiDirectory)); err != nil {
		return fmt.Errorf("%w: %w", ErrStart, err)
	}
	if err := hostedvcsproviders.Bundle(h.Getenv, ca(h), filepath.Join(h.Directory, bundleFile)); err != nil {
		return err
	}
	s := secrets{Password: hostedvcsproviders.Token(24), Keystore: hostedvcsproviders.Token(16)}
	h.Secret(s.Password)
	h.Secret(s.Keystore)
	if err := journal.WriteJSON(filepath.Join(h.Directory, secretsFile), s); err != nil {
		return fmt.Errorf("%w: %w", ErrStart, err)
	}
	keystore, err := encode(filepath.Join(h.Directory, pkiDirectory), s.Keystore)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(h.Directory, keystoreFile), keystore, 0o600); err != nil {
		return fmt.Errorf("%w: %w", ErrStart, err)
	}
	mount, err := hostedvcsproviders.Mounted(h.Directory, map[string]string{filepath.Join(h.Directory, keystoreFile): keystoreFile})
	if err != nil {
		return err
	}
	u, err := url.Parse(Host)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrStart, err)
	}
	name := p.Container(h)
	env := []string{
		"SERVER_SSL_KEY_STORE_PASSWORD=" + s.Keystore, "SERVER_SSL_KEY_PASSWORD=" + s.Keystore,
		"SETUP_LICENSE=" + h.Getenv(EnvLicense), "SETUP_SYSADMIN_PASSWORD=" + s.Password,
	}
	if err := hostedvcsproviders.RunContainer(ctx, h, name, p.image(), env,
		"-p", "127.0.0.1:"+u.Port()+":"+u.Port(), "-v", mount+":/opt/lab:ro",
		"-e", "SERVER_SSL_ENABLED=true", "-e", "SERVER_SSL_KEY_STORE=/opt/lab/"+keystoreFile,
		"-e", "SERVER_SSL_KEY_STORE_TYPE=PKCS12",
		"-e", "SERVER_SSL_KEY_STORE_PASSWORD", "-e", "SERVER_SSL_KEY_PASSWORD",
		"-e", "SEARCH_ENABLED=false",
		"-e", "SETUP_DISPLAYNAME=infraweave lab", "-e", "SETUP_BASEURL="+Host,
		"-e", "SETUP_LICENSE", "-e", "SETUP_SYSADMIN_USERNAME=admin", "-e", "SETUP_SYSADMIN_PASSWORD",
		"-e", "SETUP_SYSADMIN_DISPLAYNAME=infraweave lab", "-e", "SETUP_SYSADMIN_EMAILADDRESS=lab@infraweave.invalid",
	); err != nil {
		return err
	}
	th, err := hostedvcsproviders.Trusting(h, ca(h))
	if err != nil {
		return err
	}
	err = hostedvcsproviders.Poll(ctx, h, readyBound, readyInterval, "Bitbucket's /status answered RUNNING", func(ctx context.Context) (bool, string, error) {
		var status struct {
			State string `json:"state"`
		}
		r := hostedvcsproviders.Request{Method: http.MethodGet, URL: p.host() + "/status", Decode: &status}
		code, err := hostedvcsproviders.Call(ctx, th, r)
		if err != nil {
			return false, err.Error(), nil
		}
		if code != http.StatusOK {
			return false, fmt.Sprintf("HTTP %d", code), nil
		}
		return status.State == "RUNNING", "state " + status.State, nil
	})
	if err != nil {
		return fmt.Errorf("%w: %w\n%s", ErrStart, err, hostedvcsproviders.Logs(context.WithoutCancel(ctx), h, name))
	}
	return nil
}

// encode returns the fixture's key and certificate in dir as a PKCS #12
// keystore under password, with the CA that signs the certificate. The
// keystore names its key by the certificate's SHA-1, as PKCS #12's
// localKeyId does, which fips140=only refuses; the key itself is sealed
// with AES-256 under PBKDF2 and SHA-256, and Bitbucket reads it over the
// container's mount, not the network.
func encode(dir, password string) ([]byte, error) {
	block := func(file string) ([]byte, error) {
		raw, err := os.ReadFile(filepath.Join(dir, file)) //nolint:gosec // the run's own fixture
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrStart, err)
		}
		b, _ := pem.Decode(raw)
		if b == nil {
			return nil, fmt.Errorf("%w: %s is not PEM", ErrStart, file)
		}
		return b.Bytes, nil
	}
	der, err := block(pki.Key)
	if err != nil {
		return nil, err
	}
	key, err := x509.ParsePKCS8PrivateKey(der)
	if err != nil {
		return nil, fmt.Errorf("%w: the server key: %w", ErrStart, err)
	}
	certs := make([]*x509.Certificate, 2)
	for i, file := range []string{pki.Certificate, pki.CA} {
		der, err := block(file)
		if err != nil {
			return nil, err
		}
		if certs[i], err = x509.ParseCertificate(der); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrStart, file, err)
		}
	}
	var out []byte
	fips140.WithoutEnforcement(func() {
		out, err = pkcs12.Modern2023.Encode(key, certs[0], certs[1:], password)
	})
	if err != nil {
		return nil, fmt.Errorf("%w: the keystore: %w", ErrStart, err)
	}
	return out, nil
}

func readSecrets(h hostedvcsproviders.Host) (secrets, error) {
	var s secrets
	raw, err := os.ReadFile(filepath.Join(h.Directory, secretsFile)) //nolint:gosec // the run's own file
	if err == nil {
		err = json.Unmarshal(raw, &s)
	}
	if err != nil || s.Password == "" {
		return s, fmt.Errorf("%w: the administrator's password Start made is unreadable", ErrStart)
	}
	return s, nil
}

// Environment is the administrator's password for the root and the
// push of the fixed history, and the run's CA for Terraform, git and the
// tests.
func (p Provider) Environment(h hostedvcsproviders.Host) (map[string]string, error) {
	s, err := readSecrets(h)
	if err != nil {
		return nil, err
	}
	return map[string]string{
		"TF_VAR_host": p.host(), "TF_VAR_admin_password": s.Password, "TF_VAR_ca_file": ca(h),
		"SEED_USER": "admin", "SEED_TOKEN": s.Password,
		"GIT_SSL_CAINFO": filepath.Join(h.Directory, bundleFile), hostedvcsproviders.EnvTestCAFile: ca(h),
	}, nil
}

// TestEnv names the repositories, the host and the integration's
// project access token the root made.
func (Provider) TestEnv(_ hostedvcsproviders.Host, outputs map[string]string) (map[string]string, error) {
	return hostedvcsproviders.Outputs(outputs, map[string]string{
		hostedvcsproviders.EnvTestHost: outputs["host"], hostedvcsproviders.EnvTestUser: outputs["user"], hostedvcsproviders.EnvTestToken: outputs["token"],
	})
}

// Sweep sweeps nothing: the container lives for one run.
func (Provider) Sweep(context.Context, hostedvcsproviders.Host) ([]string, error) { return nil, nil }

// Remaining reads back the run's repositories in the root's project; their
// hooks go with them.
func (p Provider) Remaining(ctx context.Context, h hostedvcsproviders.Host, r hostedvcsproviders.Readback) (hostedvcsproviders.Remaining, error) {
	s, err := readSecrets(h)
	if err != nil {
		return hostedvcsproviders.Remaining{}, err
	}
	th, err := hostedvcsproviders.Trusting(h, ca(h))
	if err != nil {
		return hostedvcsproviders.Remaining{}, err
	}
	auth := hostedvcsproviders.Basic("admin", s.Password)
	repo := func(name string) string {
		return p.host() + "/rest/api/1.0/projects/" + Project + "/repos/" + url.PathEscape(name)
	}
	return hostedvcsproviders.ReadBack(ctx, h, r, func(ctx context.Context, name string) (bool, error) {
		return hostedvcsproviders.Exists(ctx, th, repo(name), auth)
	}, func(ctx context.Context, name string) error {
		return hostedvcsproviders.Delete(ctx, th, repo(name), auth)
	})
}

// Stop removes the container and reads back that it is gone.
func (p Provider) Stop(ctx context.Context, h hostedvcsproviders.Host) error {
	return hostedvcsproviders.RemoveContainer(ctx, h, p.Container(h))
}
