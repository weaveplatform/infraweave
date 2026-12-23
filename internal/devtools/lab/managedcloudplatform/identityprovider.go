package managedcloudplatform

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/deployedserver"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/stages"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// identityProviderVariable is the environment variable that carries the
// hosting root's identity_provider. The configuration holds Dex's client
// secret, which the variables file the run-state store keeps never does.
const identityProviderVariable = "TF_VAR_identity_provider"

// dexPort is the port Dex listens on, which every hosting root forwards to.
const dexPort = "5556"

var errIssuer = errors.New("the platform output's issuer is not an HTTPS URL of its own origin without credentials, query or fragment")

// identityProvider is the hosting root's identity_provider variable: Dex's
// pinned image and its configuration as JSON, without the issuer, which
// each root sets to the address it serves Dex at.
type identityProvider struct {
	Image  string `json:"image"`
	Config string `json:"config"`
}

// The part of Dex's configuration a run sets, in Dex's own field names.
type (
	dexConfig struct {
		Storage          dexStorage    `json:"storage"`
		Web              dexWeb        `json:"web"`
		OAuth2           dexOAuth2     `json:"oauth2"`
		EnablePasswordDB bool          `json:"enablePasswordDB"` //nolint:tagliatelle // Dex's own key
		StaticPasswords  []dexPassword `json:"staticPasswords"`
		StaticClients    []dexClient   `json:"staticClients"`
	}
	dexStorage struct {
		Type string `json:"type"`
	}
	dexWeb struct {
		HTTP string `json:"http"`
	}
	dexOAuth2 struct {
		SkipApprovalScreen bool   `json:"skipApprovalScreen"`
		PasswordConnector  string `json:"passwordConnector"`
	}
	dexPassword struct {
		Email    string `json:"email"`
		Hash     string `json:"hash"`
		Username string `json:"username"`
		UserID   string `json:"userID"` //nolint:tagliatelle // Dex's own key
	}
	dexClient struct {
		ID           string   `json:"id"`
		Secret       string   `json:"secret"`
		Name         string   `json:"name"`
		RedirectURIs []string `json:"redirectURIs"` //nolint:tagliatelle // Dex's own key
	}
)

// identityProvider is the Dex that signs the run's test user in to the
// deployment at domain.
func (s Secrets) identityProvider(domain string) identityProvider {
	// A struct of strings always encodes.
	raw, _ := json.Marshal(dexConfig{ //nolint:gosec // the hosting root's sensitive variable
		Storage:          dexStorage{Type: "memory"},
		Web:              dexWeb{HTTP: "0.0.0.0:" + dexPort},
		OAuth2:           dexOAuth2{SkipApprovalScreen: true, PasswordConnector: "local"},
		EnablePasswordDB: true,
		StaticPasswords: []dexPassword{{
			Email: s.IDP.UserEmail, Hash: s.IDP.UserPasswordBcrypt, Username: "lab-user", UserID: "infraweave-lab-user",
		}},
		StaticClients: []dexClient{{
			ID: s.IDP.ClientID, Secret: s.IDP.ClientSecret, Name: "infraweave",
			RedirectURIs: []string{"https://" + domain + deployedserver.OIDCCallbackPath},
		}},
	})
	return identityProvider{Image: deps.ImageDex, Config: string(raw)}
}

// withIdentityProvider is env with idp added to what the hosting stage's
// Terraform commands start with, and to no other stage's.
func withIdentityProvider(env func(stages.Stage) []string, idp identityProvider) func(stages.Stage) []string {
	raw, _ := json.Marshal(idp)
	return func(st stages.Stage) []string {
		var out []string
		if env != nil {
			out = env(st)
		}
		if st.Role == capabilityprofile.RootHostingDeployment {
			out = append(out, identityProviderVariable+"="+string(raw))
		}
		return out
	}
}

// checkIssuer holds a hosting root's issuer to one a client on the
// internet signs in through. Its origin is not the platform's: the sign-in
// tells the two apart by host and port.
func checkIssuer(issuer, publicURL string) error {
	u, err := url.Parse(issuer)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		"https://"+u.Host == publicURL {
		return fmt.Errorf("%w: %w", ErrHosting, errIssuer)
	}
	return nil
}
