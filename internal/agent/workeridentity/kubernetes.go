package workeridentity

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
)

// ErrNotProjected is a worker whose environment names no projected
// service account token.
var ErrNotProjected = errors.New("the worker's cluster projects it no service account token: " +
	federatedTokenFile + " is not set, as the azure.workload.identity/use Pod label has it")

// ErrProjectedAudience is a projected token of another audience than the
// one asked for, which the relying party would refuse.
var ErrProjectedAudience = errors.New("the projected service account token is not for the audience")

// Kubernetes is the service account of the worker's Pod, whose token the
// cluster projects into the file AZURE_FEDERATED_TOKEN_FILE names.
type Kubernetes struct{}

// Token reads the projected token, which carries the one audience it is
// projected for. The kubelet replaces the file's token once a fifth of
// its lifetime is left, so the file is read on every call: a token kept
// from an earlier one may expire while a run still presents it.
func (Kubernetes) Token(_ context.Context, audience string) (string, error) {
	file := os.Getenv(federatedTokenFile)
	if file == "" {
		return "", ErrNotProjected
	}
	raw, err := os.ReadFile(file) //nolint:gosec // the Pod's own environment names the file
	if err != nil {
		return "", fmt.Errorf("the projected service account token: %w", err)
	}
	tok := strings.TrimSpace(string(raw))
	if tok != "" && !slices.Contains(audiences(tok), audience) {
		return "", fmt.Errorf("%w %s", ErrProjectedAudience, audience)
	}
	return tok, nil
}

// audiences are the aud of a service account token, which Kubernetes
// always writes as a list, read without verifying it; none for a token
// that is no JWT.
func audiences(tok string) []string {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return nil
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Audiences []string `json:"aud"`
	}
	if err != nil || json.Unmarshal(payload, &claims) != nil {
		return nil
	}
	return claims.Audiences
}
