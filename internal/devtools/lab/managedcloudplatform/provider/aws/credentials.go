package aws

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
)

const (
	roleVariable      = "AWS_ROLE_ARN"
	tokenFileVariable = "AWS_WEB_IDENTITY_TOKEN_FILE" //nolint:gosec // the variable's name, not a credential
	sessionVariable   = "AWS_ROLE_SESSION_NAME"

	// audience is what AWS STS accepts a GitHub token for.
	audience    = "sts.amazonaws.com"
	sessionName = "infraweave-lab"
	tokenFile   = "aws-web-identity-token"
)

// staticCredentials are what the SDKs prefer to a web identity token file,
// so they are dropped when the file is used.
var staticCredentials = []string{"AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN"}

func (p *Provider) tokenPath() string { return filepath.Join(p.credentials, tokenFile) }

// jobCanAssume is whether environ belongs to a job that may mint GitHub
// tokens and names the role to assume.
func jobCanAssume(environ []string) bool {
	if _, err := ciidentity.FromEnviron(environ); err != nil {
		return false
	}
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, roleVariable+"="); ok && v != "" {
			return true
		}
	}
	return false
}

// Environment is base as the aws CLI, Terraform's provider and its S3
// backend start with it. In a job that may mint tokens, with AWS_ROLE_ARN
// set, static keys are replaced by the web identity token file, so each
// process assumes the role itself and renews when its session expires.
// Otherwise base is returned unchanged.
func (p *Provider) Environment(base []string) []string {
	if !jobCanAssume(base) {
		return base
	}
	drop := append([]string{tokenFileVariable, sessionVariable}, staticCredentials...)
	out := make([]string, 0, len(base)+2)
	for _, kv := range base {
		name, _, _ := strings.Cut(kv, "=")
		if !contains(drop, name) {
			out = append(out, kv)
		}
	}
	return append(out, tokenFileVariable+"="+p.tokenPath(), sessionVariable+"="+sessionName)
}

func contains(names []string, name string) bool {
	for _, n := range names {
		if n == name {
			return true
		}
	}
	return false
}

// Refresh writes a fresh token for AWS STS to the web identity token file.
// Outside a job that may mint tokens, or without AWS_ROLE_ARN, it does
// nothing and the caller's own profile is used.
func (p *Provider) Refresh(ctx context.Context) error {
	environ := os.Environ()
	if !jobCanAssume(environ) {
		return nil
	}
	source, _ := ciidentity.FromEnviron(environ)
	token, err := source.Token(ctx, audience)
	if err != nil {
		return fmt.Errorf("fetch a token for AWS STS: %w", err)
	}
	if err := ciidentity.WriteFile(p.tokenPath(), token); err != nil {
		return fmt.Errorf("keep the web identity token: %w", err)
	}
	return nil
}
