package gcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// ServerLog reads the Cloud Run service's entries since since, or those
// whose msg is provider.ServerStartMessage for a zero since, from Cloud Logging, oldest first, through
// gcloud logging read. Cloud Run keeps a JSON line the server writes as
// the entry's jsonPayload, which ServerLog writes back compacted to one line.
func (p *Provider) ServerLog(ctx context.Context, d provider.Deployment, since time.Time) (io.ReadCloser, error) {
	var platform struct {
		Service string `json:"service"`
	}
	if err := json.Unmarshal(d.Platform, &platform); err != nil {
		return nil, fmt.Errorf("%w: the platform output: %w", ErrCoverageDeployment, err)
	}
	m := serviceID.FindStringSubmatch(platform.Service)
	if m == nil || m[1] != d.Identifiers[ProjectIDKey] {
		return nil, ErrCoverageDeployment
	}
	which := fmt.Sprintf(`jsonPayload.msg=%q`, provider.ServerStartMessage)
	if !since.IsZero() {
		which = fmt.Sprintf(`timestamp>=%q`, since.UTC().Format(time.RFC3339))
	}
	filter := fmt.Sprintf(`resource.type="cloud_run_revision" AND resource.labels.service_name=%q AND resource.labels.location=%q AND %s`,
		m[3], m[2], which)
	var entries []struct {
		JSONPayload json.RawMessage `json:"jsonPayload"`
		TextPayload string          `json:"textPayload"`
	}
	if err := p.gcloud(ctx, &entries, "logging", "read", filter, "--project", m[1], "--order", "asc", "--freshness", "1d"); err != nil {
		return nil, err
	}
	var b bytes.Buffer
	for _, e := range entries {
		if len(e.JSONPayload) > 0 {
			if err := json.Compact(&b, e.JSONPayload); err != nil {
				return nil, fmt.Errorf("%w: gcloud logging read answered a malformed entry", provider.ErrUnavailable)
			}
		} else {
			b.WriteString(strings.TrimRight(e.TextPayload, "\n"))
		}
		b.WriteByte('\n')
	}
	return io.NopCloser(bytes.NewReader(b.Bytes())), nil
}
