package aws

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// ServerPrincipal is provider.ServerPrincipalOf.
func (*Provider) ServerPrincipal(_ context.Context, d provider.Deployment, targetCloud string) (provider.TrustedPrincipal, error) {
	return provider.ServerPrincipalOf(d, targetCloud) //nolint:wrapcheck // the helper names the missing value
}

// WorkerPrincipal is provider.WorkerPrincipalOf.
func (*Provider) WorkerPrincipal(_ context.Context, w deployment.WorkerHosting, target provider.Target) (provider.TrustedPrincipal, error) {
	return provider.WorkerPrincipalOf(w, target) //nolint:wrapcheck // the helper names the missing value
}

// assumeEvents are the CloudTrail events of a relying party's use: a run's
// token exchanged for a role, and a role assumed from the server's or a
// launcher's session. Each names the run in its role session name, which
// the product starts with the run's ID.
var assumeEvents = []string{"AssumeRoleWithWebIdentity", "AssumeRole"}

// AuditRecords looks up the CloudTrail management events of assumeEvents
// in ids' region since since, which the CLI pages through to the end, and
// keeps each whose role session name starts with one of runs.
func (p *Provider) AuditRecords(ctx context.Context, ids provider.Identifiers, since time.Time, runs []string) ([]provider.AuditRecord, error) {
	region := ids[RegionKey]
	if region == "" {
		return nil, fmt.Errorf("%w: the aws identifiers name no %s", provider.ErrIdentifiers, RegionKey)
	}
	var out []provider.AuditRecord
	for _, name := range assumeEvents {
		var page struct {
			Events []struct {
				EventName       string
				EventTime       time.Time
				CloudTrailEvent string
			}
		}
		if err := p.aws(ctx, &page, region, "cloudtrail", "lookup-events",
			"--lookup-attributes", "AttributeKey=EventName,AttributeValue="+name,
			"--start-time", since.UTC().Format(time.RFC3339)); err != nil {
			return nil, err
		}
		for _, e := range page.Events {
			var event struct {
				RequestParameters struct {
					RoleSessionName string `json:"roleSessionName"`
					RoleARN         string `json:"roleArn"`
				} `json:"requestParameters"`
			}
			if json.Unmarshal([]byte(e.CloudTrailEvent), &event) != nil {
				return nil, fmt.Errorf("%w: aws cloudtrail lookup-events answered a malformed event", provider.ErrUnavailable)
			}
			for _, run := range runs {
				if run != "" && strings.HasPrefix(event.RequestParameters.RoleSessionName, run) {
					out = append(out, provider.AuditRecord{
						Run: run, Event: e.EventName, Principal: event.RequestParameters.RoleARN, Time: e.EventTime,
					})
					break
				}
			}
		}
	}
	return out, nil
}

// RelyingPartyVariables are the aws relying-party root's region: the
// region its parameters live in and its credentials name.
func (*Provider) RelyingPartyVariables(ids provider.Identifiers) (map[string]any, error) {
	if ids[RegionKey] == "" {
		return nil, fmt.Errorf("aws: %w: the relying parties need %s", provider.ErrIdentifiers, RegionKey)
	}
	return map[string]any{"region": ids[RegionKey]}, nil
}
