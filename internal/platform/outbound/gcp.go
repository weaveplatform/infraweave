package outbound

import (
	"context"

	"google.golang.org/api/option"
	"google.golang.org/api/option/internaloption"
	htransport "google.golang.org/api/transport/http"
)

// ForGCP is opts with a measured client to d for a Google Cloud SDK's REST client.
// The client signs in as opts say, with Application Default Credentials
// unless they say otherwise. The SDK's own request for a token is not counted.
func ForGCP(ctx context.Context, d Dependency, opts ...option.ClientOption) ([]option.ClientOption, error) {
	signed, _, err := htransport.NewClient(ctx, append([]option.ClientOption{
		option.WithScopes("https://www.googleapis.com/auth/cloud-platform"), internaloption.EnableNewAuthLibrary(),
	}, opts...)...)
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller names the service
	}
	measured := *signed
	measured.Transport = Transport(d, signed.Transport)
	return append(opts, option.WithHTTPClient(&measured)), nil
}
