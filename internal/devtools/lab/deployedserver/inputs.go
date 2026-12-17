package deployedserver

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/oklog/ulid/v2"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/password"
	"github.com/weaveplatform/infraweave/test/deps"
)

// What Dex knows the platform and its test user by. The issuer names Dex
// at its network alias, which the run's CA signs Dex's certificate for.
const (
	DexIssuer   = "https://dex:5556"
	DexClientID = "infraweave-lab"
	DexUser     = "lab-user@example.com"
	// OIDCCallbackPath is the server's OpenID Connect callback, below its
	// public URL: Dex's redirect URI.
	OIDCCallbackPath = "/auth/oidc/callback"
)

// What the server reaches the services by on the run's Docker network: their
// aliases and the credentials test/terraform/local-docker-services gives them.
const (
	databaseURL          = "postgres://infraweave:infraweave@postgres:5432/infraweave?sslmode=disable" //nolint:gosec // the run's own throwaway database
	objectStoreEndpoint  = "http://objectstore:9000"
	objectStoreAccessKey = "infraweave"
	objectStoreSecretKey = "infraweave-secret" //nolint:gosec // the run's own throwaway store
	// Bucket is the server's bucket, which the platform creates before the
	// server starts.
	Bucket = "infraweave"
)

// Where the root uploads the server's files in its container.
const (
	containerConfig = "/etc/infraweave/config.yaml"
	containerKEK    = "/etc/infraweave/kek"
	containerCA     = "/etc/infraweave/ca.pem"
)

// The private inputs in the run's server directory.
const (
	configFile     = "config.yaml"
	kekFile        = "kek"
	dexSecretsFile = "dex.json"
	journalFile    = "onboarding.json"
)

// secrets are a run's credentials: the onboarding secrets, the server's
// KEK, and the operator key's hash the server's configuration holds.
type secrets struct {
	onboard.Secrets
	kek                string
	operatorSHA256     string
	userPasswordBcrypt string
}

// newSecrets makes a run's credentials, each random, and the hashes the
// server and Dex check them against: the break-glass password's PBKDF2,
// the test user's bcrypt and the operator secret's SHA-256.
func newSecrets() (secrets, error) {
	s := secrets{Secrets: onboard.Secrets{
		OperatorID: ulid.Make().String(), ClientID: DexClientID, UserEmail: DexUser,
	}}
	for _, v := range []*string{&s.OperatorSecret, &s.BreakGlassPassword, &s.ClientSecret, &s.UserPassword} {
		*v = base64.RawURLEncoding.EncodeToString(random())
	}
	s.kek = base64.StdEncoding.EncodeToString(random())
	sum := sha256.Sum256([]byte(s.OperatorSecret))
	s.operatorSHA256 = hex.EncodeToString(sum[:])
	var err error
	if s.BreakGlassHash, err = hash(password.PBKDF2, s.BreakGlassPassword); err != nil {
		return s, err
	}
	s.userPasswordBcrypt, err = hash(password.Bcrypt, s.UserPassword)
	return s, err
}

// random is 32 random bytes.
func random() []byte {
	b := make([]byte, 32)
	// crypto/rand.Read never returns an error.
	_, _ = rand.Read(b)
	return b
}

func hash(scheme, secret string) (string, error) {
	var out bytes.Buffer
	if err := password.Hash(scheme, strings.NewReader(secret+"\n"), &out); err != nil {
		return "", fmt.Errorf("%s hash: %w", scheme, err)
	}
	return strings.TrimSpace(out.String()), nil
}

// redactor redacts every secret of s.
func (s secrets) redactor() *evidence.Redactor {
	r := &evidence.Redactor{}
	for _, v := range []string{s.OperatorSecret, s.BreakGlassPassword, s.ClientSecret, s.UserPassword, s.kek} {
		r.Secret(v, "[redacted]")
	}
	return r
}

// config is the server's configuration: its public URL, the run's
// PostgreSQL and object store at their aliases, the local KEK from its
// file, the operator key's hash, the run's CA for Gitea, and vendor
// indexes on a closed port, since a run fetches no release. JSON is YAML,
// so the server's strict decode reads it.
func (s secrets) config(publicURL string) []byte {
	closed := func(name string) string { return "http://127.0.0.1:1/" + name }
	// Maps of strings, booleans and lists always encode.
	raw, _ := json.MarshalIndent(map[string]any{
		"server":   map[string]any{"public_url": publicURL, "shutdown": map[string]any{"ready_delay": "0s"}},
		"database": map[string]any{"url": databaseURL},
		"secrets":  map[string]any{"kek": map[string]any{"provider": "local", "local": map[string]any{"key_file": containerKEK}}},
		"objectstore": map[string]any{"driver": "s3", "s3": map[string]any{
			"bucket": Bucket, "endpoint": objectStoreEndpoint, "region": deps.ObjectStoreRegion, "path_style": true,
		}},
		"auth": map[string]any{"operator": map[string]any{"keys": []any{
			map[string]any{"id": s.OperatorID, "secret_sha256": s.operatorSHA256},
		}}},
		"vcs": map[string]any{"ca_file": containerCA},
		"vendors": map[string]any{
			"terraform_index": closed("terraform"), "opentofu_index": closed("opentofu"), "terragrunt_index": closed("terragrunt"),
		},
	}, "", "  ")
	return raw
}

// write writes the root's private inputs to dir, each readable by its
// owner alone, and returns the root's dex and server variables for the
// image and the front at publicURL.
func (s secrets) write(dir, image, publicURL string) (*localdockerservices.DexVariables, *localdockerservices.ServerVariables, error) {
	held := localdockerservices.DexSecrets{ClientSecret: s.ClientSecret, UserPasswordBcrypt: s.userPasswordBcrypt}
	// A struct of strings always encodes.
	dex, _ := json.Marshal(held) //nolint:gosec // the private file Dex's configuration reads
	for name, data := range map[string][]byte{configFile: s.config(publicURL), kekFile: []byte(s.kek), dexSecretsFile: dex} {
		if err := evidence.WritePrivate(filepath.Join(dir, name), data); err != nil {
			return nil, nil, err //nolint:wrapcheck // names the file
		}
	}
	return &localdockerservices.DexVariables{
		Image: deps.ImageDex, Issuer: DexIssuer, ClientID: s.ClientID,
		RedirectURI: publicURL + OIDCCallbackPath, UserEmail: s.UserEmail,
		SecretsFile: filepath.Join(dir, dexSecretsFile),
	}, &localdockerservices.ServerVariables{
		Image: image, ConfigFile: filepath.Join(dir, configFile), KEKFile: filepath.Join(dir, kekFile),
	}, nil
}
