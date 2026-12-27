package aws

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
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
// launcher's session.
var assumeEvents = []string{"AssumeRoleWithWebIdentity", "AssumeRole"}

// launcherRegion is where a launcher outside AWS calls the Security Token
// Service: the product's default without a region of its own. CloudTrail
// records a call only in the region that answered it.
const launcherRegion = "us-east-1"

// signInEvent is what AuditRecords reads of a CloudTrail event of
// assumeEvents.
type signInEvent struct {
	ErrorCode    string `json:"errorCode"`
	UserIdentity struct {
		UserName string `json:"userName"`
	} `json:"userIdentity"`
	RequestParameters struct {
		RoleSessionName string `json:"roleSessionName"`
		RoleARN         string `json:"roleArn"`
	} `json:"requestParameters"`
}

// uses reports whether e is a sign-in of run. The product starts a role
// session name with the run's ID; a run that exchanges its own token picks
// any session name, so there run is the stack the token's subject names. A
// refused sign-in is none: it carries the same subject as a granted one.
func (e signInEvent) uses(run string) bool {
	return run != "" && e.ErrorCode == "" &&
		(strings.HasPrefix(e.RequestParameters.RoleSessionName, run) || strings.Contains(e.UserIdentity.UserName, ":stack:"+run+":"))
}

// AuditRecords looks up the CloudTrail management events of assumeEvents
// in ids' region and in launcherRegion since since, which the CLI pages
// through to the end, and keeps each that is a sign-in of one of runs: a
// run's ID, or the stack of a run that exchanges its own token.
func (p *Provider) AuditRecords(ctx context.Context, ids provider.Identifiers, since time.Time, runs []string) ([]provider.AuditRecord, error) {
	region := ids[RegionKey]
	if region == "" {
		return nil, fmt.Errorf("%w: the aws identifiers name no %s", provider.ErrIdentifiers, RegionKey)
	}
	var out []provider.AuditRecord
	for _, name := range assumeEvents {
		for _, r := range slices.Compact([]string{region, launcherRegion}) {
			records, err := p.signIns(ctx, r, name, since, runs)
			if err != nil {
				return nil, err
			}
			out = append(out, records...)
		}
	}
	return out, nil
}

// signIns are the records of runs among region's CloudTrail events named
// name since since.
func (p *Provider) signIns(ctx context.Context, region, name string, since time.Time, runs []string) ([]provider.AuditRecord, error) {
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
	var out []provider.AuditRecord
	for _, e := range page.Events {
		var event signInEvent
		if json.Unmarshal([]byte(e.CloudTrailEvent), &event) != nil {
			return nil, fmt.Errorf("%w: aws cloudtrail lookup-events answered a malformed event", provider.ErrUnavailable)
		}
		if i := slices.IndexFunc(runs, event.uses); i >= 0 {
			out = append(out, provider.AuditRecord{
				Run: runs[i], Event: e.EventName, Principal: event.RequestParameters.RoleARN, Time: e.EventTime,
			})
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
