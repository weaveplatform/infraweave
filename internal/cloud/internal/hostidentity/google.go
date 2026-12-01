package hostidentity

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"cloud.google.com/go/compute/metadata"
)

// Metadata is the service account of the server's Google Cloud host, as
// its metadata server answers it.
type Metadata struct {
	md *metadata.Client
}

// NewMetadata answers the host's service account, read through client,
// the metadata package's own when nil, which reaches the metadata server
// directly, past any proxy the environment names.
func NewMetadata(client *http.Client) *Metadata {
	return &Metadata{md: metadata.NewClient(client)}
}

// Token asks the metadata server for an ID token of the default service
// account whose aud is audience, in the full format, which names the
// account's unique ID as sub.
func (m *Metadata) Token(ctx context.Context, audience string) (string, error) {
	q := url.Values{"audience": {audience}, "format": {"full"}}
	tok, err := m.md.GetWithContext(ctx, "instance/service-accounts/default/identity?"+q.Encode())
	if err != nil {
		return "", fmt.Errorf("the Google Cloud metadata server: %w", err)
	}
	if tok = strings.TrimSpace(tok); tok == "" {
		return "", fmt.Errorf("the Google Cloud metadata server: %w", ErrEmpty)
	}
	return tok, nil
}
