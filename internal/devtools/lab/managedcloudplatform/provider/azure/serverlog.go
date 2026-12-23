package azure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// What the azure hosting root's server log is: the inventory kind of the
// Log Analytics workspace its Container Apps environment sends console
// logs to, and the server container's name.
const (
	workspaceKind   = "Microsoft.OperationalInsights/workspaces"
	serverContainer = "infraweave"
)

// ErrServerLogDeployment is returned for a deployment whose inventory
// names no Log Analytics workspace or container app of its subscription.
var ErrServerLogDeployment = errors.New("the azure deployment names no Log Analytics workspace or container app")

// ServerLog reads the server container's console lines since since, or
// those holding provider.ServerStartMessage for a zero since, from the deployment's Log Analytics
// workspace, oldest first. The workspace keeps every line a replica
// wrote; az containerapp logs show streams only a replica's last 300,
// from which a server that has answered requests has long dropped its
// start line.
func (p *Provider) ServerLog(ctx context.Context, d provider.Deployment, since time.Time) (io.ReadCloser, error) {
	subscription := d.Identifiers[SubscriptionKey]
	var workspace string
	_, app := serverApp(d)
	for _, raw := range d.Inventory {
		var e struct {
			Kind string `json:"kind"`
			ID   string `json:"id"`
		}
		if json.Unmarshal(raw, &e) != nil || e.Kind != workspaceKind {
			continue
		}
		parts := resourceID.FindStringSubmatch(e.ID)
		if parts != nil && strings.EqualFold(parts[1], subscription) {
			workspace = e.ID
		}
	}
	if !uuid.MatchString(subscription) || workspace == "" || !appName.MatchString(app) {
		return nil, ErrServerLogDeployment
	}
	var customer string
	if err := p.readJSON(ctx, &customer, "az", "monitor", "log-analytics", "workspace", "show", "--ids", workspace,
		"--query", "customerId", "--output", "json"); err != nil {
		return nil, err
	}
	if !uuid.MatchString(customer) {
		return nil, fmt.Errorf("%w: the workspace answered no customer ID", provider.ErrUnavailable)
	}
	which := "Log_s has '" + provider.ServerStartMessage + "'"
	if !since.IsZero() {
		which = "TimeGenerated >= datetime(" + since.UTC().Format(time.RFC3339) + ")"
	}
	query := fmt.Sprintf("ContainerAppConsoleLogs_CL | where ContainerAppName_s == '%s' and ContainerName_s == '%s' and %s "+
		"| order by TimeGenerated asc | project Log_s", app, serverContainer, which)
	var rows []struct {
		Log string `json:"Log_s"` //nolint:tagliatelle // the table's column
	}
	if err := p.readJSON(ctx, &rows, "az", "monitor", "log-analytics", "query", "--workspace", customer,
		"--analytics-query", query, "--timespan", "P1D", "--output", "json"); err != nil {
		return nil, err
	}
	var b strings.Builder
	for _, r := range rows {
		b.WriteString(strings.TrimRight(r.Log, "\n"))
		b.WriteByte('\n')
	}
	return io.NopCloser(strings.NewReader(b.String())), nil
}
