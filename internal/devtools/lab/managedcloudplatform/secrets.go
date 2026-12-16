package managedcloudplatform

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/oklog/ulid/v2"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/deployedserver"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/password"
)

// SecretsFile, in the run directory, holds the run's generated
// credentials, readable by its owner alone.
const SecretsFile = "secrets.json"

// ErrSecrets is returned when the run's credentials cannot be generated
// or kept. Its text never holds a secret.
var ErrSecrets = errors.New("the run's credentials")

// Secrets are a cloud run's credentials. They exist only in SecretsFile
// and, hashed, in the deployment and Dex; none reaches a Terraform
// variable, the journal or evidence.
type Secrets struct {
	Operator   OperatorKey    `json:"operator"`
	BreakGlass BreakGlass     `json:"breakGlass"`
	IDP        DexCredentials `json:"idp"`
}

// OperatorKey is the deployment's operator key; the deployment holds only
// its secret's SHA-256.
type OperatorKey struct {
	ID     string `json:"id"`
	Secret string `json:"secret"`
}

// BreakGlass is each organization's break-glass credential; the
// deployment holds only Hash, the password's PBKDF2.
type BreakGlass struct {
	Login    string `json:"login"`
	Password string `json:"password"`
	Hash     string `json:"hash"`
}

// DexCredentials are the runner's Dex client and test user; Dex holds
// the client secret and UserPasswordBcrypt, the user password's bcrypt.
type DexCredentials struct {
	ClientID           string `json:"clientId"`
	ClientSecret       string `json:"clientSecret"`
	UserEmail          string `json:"userEmail"`
	UserPassword       string `json:"userPassword"`
	UserPasswordBcrypt string `json:"userPasswordBcrypt"`
}

// generateSecrets generates the run's credentials, each secret 32 random
// bytes in unpadded base64url and the operator key's ID a ULID, hashes
// both passwords in process and writes them to directory's SecretsFile,
// created new and private. A file already there is refused: the
// deployment holds the hashes of the credentials it was applied with, and
// new ones would never sign in to it.
func generateSecrets(directory string) (Secrets, error) {
	s, err := newSecrets()
	if err != nil {
		return Secrets{}, err
	}
	if err := writeSecrets(directory, s); err != nil {
		return Secrets{}, err
	}
	return s, nil
}

// newSecrets generates and hashes the run's credentials without writing
// them anywhere. The two hashes are the generation's cost: PBKDF2 and bcrypt
// are deliberately slow, and slower again under the race detector.
func newSecrets() (Secrets, error) {
	s := Secrets{
		Operator:   OperatorKey{ID: ulid.Make().String(), Secret: randomSecret()},
		BreakGlass: BreakGlass{Login: onboard.BreakGlassLogin, Password: randomSecret()},
		IDP: DexCredentials{
			ClientID: deployedserver.DexClientID, ClientSecret: randomSecret(),
			UserEmail: deployedserver.DexUser, UserPassword: randomSecret(),
		},
	}
	var err error
	if s.BreakGlass.Hash, err = hash(password.PBKDF2, s.BreakGlass.Password); err != nil {
		return Secrets{}, err
	}
	if s.IDP.UserPasswordBcrypt, err = hash(password.Bcrypt, s.IDP.UserPassword); err != nil {
		return Secrets{}, err
	}
	return s, nil
}

// writeSecrets writes s to directory's SecretsFile, created new and
// private, so a file already there is refused.
func writeSecrets(directory string, s Secrets) error {
	// A struct of strings always encodes.
	raw, _ := json.Marshal(s) //nolint:gosec // the run's private secrets file
	path := filepath.Join(directory, SecretsFile)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) //nolint:gosec // the run's own directory
	if err != nil {
		return fmt.Errorf("%w: %w", ErrSecrets, err)
	}
	_, err = f.Write(raw)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("%w: write %s: %w", ErrSecrets, SecretsFile, err)
	}
	return nil
}

// randomSecret is 32 random bytes in unpadded base64url.
func randomSecret() string {
	b := make([]byte, 32)
	// crypto/rand.Read never returns an error.
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// hash is the scheme hash of secret, from the password package in
// process. Its error names the scheme alone: what the hasher says is not
// quoted, so no part of the password can reach it.
func hash(scheme, secret string) (string, error) {
	var out bytes.Buffer
	if err := password.Hash(scheme, strings.NewReader(secret+"\n"), &out); err != nil {
		return "", fmt.Errorf("%w: the %s hash of a generated password failed", ErrSecrets, scheme)
	}
	return strings.TrimSpace(out.String()), nil
}

// redact adds every secret of s to r.
func (s Secrets) redact(r *evidence.Redactor) {
	if r == nil {
		return
	}
	for _, v := range []string{s.Operator.Secret, s.BreakGlass.Password, s.IDP.ClientSecret, s.IDP.UserPassword} {
		r.Secret(v, "[redacted]")
	}
}

// onboarding is what onboarding authenticates with.
func (s Secrets) onboarding() onboard.Secrets {
	return onboard.Secrets{
		OperatorID: s.Operator.ID, OperatorSecret: s.Operator.Secret,
		BreakGlassPassword: s.BreakGlass.Password, BreakGlassHash: s.BreakGlass.Hash,
		ClientID: s.IDP.ClientID, ClientSecret: s.IDP.ClientSecret,
		UserEmail: s.IDP.UserEmail, UserPassword: s.IDP.UserPassword,
	}
}

// dex is what the runner's Dex is configured with.
func (s Secrets) dex() localdockerservices.DexSecrets {
	return localdockerservices.DexSecrets{ClientSecret: s.IDP.ClientSecret, UserPasswordBcrypt: s.IDP.UserPasswordBcrypt}
}

// operatorKey is one entry of the hosting root's operator_keys variable.
type operatorKey struct {
	ID           string `json:"id"`
	SecretSHA256 string `json:"secret_sha256"` //nolint:tagliatelle // the hosting root's variable
}

// operatorKeys is the hosting root's operator_keys: the key's ID and the
// lower-case hex SHA-256 of its secret.
func (s Secrets) operatorKeys() []operatorKey {
	sum := sha256.Sum256([]byte(s.Operator.Secret))
	return []operatorKey{{ID: s.Operator.ID, SecretSHA256: hex.EncodeToString(sum[:])}}
}
