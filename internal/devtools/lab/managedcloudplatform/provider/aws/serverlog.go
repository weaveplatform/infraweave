package aws

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// What the aws hosting root's server log is: the inventory kind of its
// CloudWatch Logs group, and the stream prefix of the server container's
// streams, which the root's awslogs-stream-prefix and the container's
// name make.
const (
	logGroupKind       = "logs:log-group"
	serverStreamPrefix = "infraweave/infraweave/"
)

// ErrServerLogDeployment is returned for a deployment whose inventory
// names no log group, or whose identifiers name no region.
var ErrServerLogDeployment = errors.New("the aws deployment names no server log group or region")

// ServerLog reads the server container's entries since since, or those
// holding provider.ServerStartMessage for a zero since, from the deployment's log group, through
// CloudWatch Logs filter-log-events, which the CLI pages through to the
// end.
func (p *Provider) ServerLog(ctx context.Context, d provider.Deployment, since time.Time) (io.ReadCloser, error) {
	region, group := d.Identifiers[RegionKey], ""
	for _, raw := range d.Inventory {
		var e struct {
			Kind string `json:"kind"`
			ID   string `json:"id"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Kind == logGroupKind {
			if _, name, ok := strings.Cut(e.ID, ":log-group:"); ok {
				group = strings.TrimSuffix(name, ":*")
			}
		}
	}
	if region == "" || group == "" {
		return nil, ErrServerLogDeployment
	}
	var out struct {
		Events []struct {
			Message string `json:"message"`
		} `json:"events"`
	}
	which := []string{"--filter-pattern", `"` + provider.ServerStartMessage + `"`}
	if !since.IsZero() {
		which = []string{"--start-time", strconv.FormatInt(since.UnixMilli(), 10)}
	}
	if err := p.aws(ctx, &out, region, append([]string{
		"logs", "filter-log-events", "--log-group-name", group,
		"--log-stream-name-prefix", serverStreamPrefix,
	}, which...)...); err != nil {
		return nil, err
	}
	var b strings.Builder
	for _, e := range out.Events {
		b.WriteString(strings.TrimRight(e.Message, "\n"))
		b.WriteByte('\n')
	}
	return io.NopCloser(strings.NewReader(b.String())), nil
}
