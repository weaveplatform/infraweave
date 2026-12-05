package dockerservices

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/password"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
)

// DexFixture is the runner-hosted Dex configuration for a deployed host.
// PlatformOrigin is the public origin that receives the OIDC callback.
type DexFixture struct {
	Issuer, PlatformOrigin string
	Secrets                onboard.Secrets
	Redactor               *evidence.Redactor
}

// UpWithDex starts the services and runner-hosted Dex for a remote deployment.
// It returns the local cleanup journal even if provisioning fails partway.
func (p *Platform) UpWithDex(ctx context.Context, r platform.Run, dex DexFixture) (journal.Deployment, error) {
	if dex.Redactor == nil {
		dex.Redactor = &evidence.Redactor{}
	}
	return p.start(ctx, r, &dex)
}

func (d DexFixture) prepare(directory string) (*dexVariables, error) {
	if !dexOrigin(d.Issuer) || !dexOrigin(d.PlatformOrigin) {
		return nil, fmt.Errorf("%w: Dex and the host need public HTTPS origins", errDeployed)
	}
	if err := pki.IssueDeployed(directory, dexHost); err != nil {
		return nil, fmt.Errorf("runner Dex TLS fixture: %w", err)
	}
	file := filepath.Join(directory, dexConfigFile)
	if err := writeDexConfig(file, d); err != nil {
		return nil, err
	}
	return &dexVariables{Image: deps.ImageDex, ConfigFile: file, Hostname: dexHost, Issuer: d.Issuer}, nil
}

func dexOrigin(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && u.Opaque == "" &&
		u.Path == "" && !u.ForceQuery && u.RawQuery == "" && u.Fragment == ""
}

func writeDexConfig(file string, d DexFixture) error {
	s := d.Secrets
	if s.ClientID == "" || s.ClientSecret == "" || s.UserEmail == "" || s.UserPassword == "" {
		return fmt.Errorf("%w: missing Dex client or test user credentials", errDeployed)
	}
	var hash bytes.Buffer
	if err := password.Hash(password.Bcrypt, strings.NewReader(s.UserPassword), &hash); err != nil {
		return fmt.Errorf("%w: Dex password: %w", errDeployed, err)
	}
	digest := strings.TrimSpace(hash.String())
	if d.Redactor != nil {
		for _, secret := range []string{s.ClientSecret, s.UserPassword, digest} {
			d.Redactor.Secret(secret, "[redacted lab credential]")
		}
	}
	doc := map[string]any{
		"issuer": d.Issuer, "storage": map[string]string{"type": "memory"},
		"web": map[string]string{
			"https": "0.0.0.0:5556", "tlsCert": "/etc/dex/tls.crt", "tlsKey": "/etc/dex/tls.key",
		},
		"enablePasswordDB": true,
		"oauth2":           map[string]any{"skipApprovalScreen": true, "passwordConnector": "local"},
		"staticClients": []map[string]any{{
			"id": s.ClientID, "secret": s.ClientSecret, "name": "infraweave",
			"redirectURIs": []string{d.PlatformOrigin + "/auth/oidc/callback"},
		}},
		"staticPasswords": []map[string]string{{
			"email": s.UserEmail, "hash": digest, "username": "lab", "userID": "infraweave-lab-user",
		}},
	}
	if err := journal.WriteJSON(file, doc); err != nil {
		return fmt.Errorf("write private Dex configuration: %w", err)
	}
	return nil
}
