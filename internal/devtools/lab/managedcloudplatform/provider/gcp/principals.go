package gcp

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/oklog/ulid/v2"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// IntegrationAccountKind is the kind of an integration's service account
// the sweep lists.
const IntegrationAccountKind = "integration-service-account"

// integrationAccount is the account ID the product gives a stack's service
// account: iw- and the stack's ULID in lower case, which is
// integration.GCPAccountID of internal/cloud. The ULID's first ten characters are
// the stack's creation time, which an integration of the stack follows.
var integrationAccount = regexp.MustCompile(`^iw-[0-7][0-9a-hjkmnp-tv-z]{25}$`)

// integrationPermissions are what the sweep's listing, delete and readback
// need, which the reaper's custom role must grant in the test project.
var integrationPermissions = []string{"iam.serviceAccounts.list", "iam.serviceAccounts.delete", "iam.serviceAccounts.get"}

var _ provider.PrincipalSweeper = (*Provider)(nil)

// integrationCreated is when the stack an integration account is named
// for was created; false for an account ID that is no integration's.
func integrationCreated(accountID string) (time.Time, bool) {
	if !integrationAccount.MatchString(accountID) {
		return time.Time{}, false
	}
	id, err := ulid.ParseStrict(strings.ToUpper(strings.TrimPrefix(accountID, "iw-")))
	if err != nil {
		return time.Time{}, false
	}
	return ulid.Time(id.Time()).UTC(), true
}

// accountPrincipal is the principal of the account email in project, with
// Keep set as the filter decides: an account ID that is not an
// integration's is kept, and so is one whose stack was created after
// cutoff. A stack never outlives the run that created it, so a stack older
// than the longest run is a dead run's, and so is its account.
func accountPrincipal(project, email string, cutoff time.Time) provider.Principal {
	accountID, _, _ := strings.Cut(email, "@")
	pr := provider.Principal{Kind: IntegrationAccountKind, ID: "projects/" + project + "/serviceAccounts/" + email, Name: accountID}
	created, ok := integrationCreated(accountID)
	switch {
	case !ok:
		pr.Keep = provider.KeepName
	case created.After(cutoff):
		pr.CreatedAt, pr.Keep = created, provider.KeepRecent
	default:
		pr.CreatedAt = created
	}
	return pr
}

// accountProjects are the projects whose service accounts the sweep
// lists: the main project and, when the identifiers name one, the
// integration project, the two projects a server's cloud.gcp.project may
// name.
func accountProjects(ids provider.Identifiers) []string {
	if integration := ids[IntegrationProjectIDKey]; integration != "" {
		return []string{ids[ProjectIDKey], integration}
	}
	return []string{ids[ProjectIDKey]}
}

// Principals lists every service account of the main project and of the
// integration project, where the runs' servers create stacks' integration
// accounts, and keeps each one that is no integration's or whose stack was
// created after cutoff.
func (p *Provider) Principals(ctx context.Context, ids provider.Identifiers, cutoff time.Time) ([]provider.Principal, error) {
	if err := check(ids); err != nil {
		return nil, err
	}
	var out []provider.Principal
	for _, project := range accountProjects(ids) {
		var accounts []struct{ Email string }
		if err := p.gcloud(ctx, &accounts, "iam", "service-accounts", "list", "--project", project); err != nil {
			return nil, err
		}
		for _, a := range accounts {
			out = append(out, accountPrincipal(project, a.Email, cutoff))
		}
	}
	return out, nil
}

// DeletePrincipal deletes the integration account pr names once its ID is
// an account of a project the sweep lists that the filter admits, through
// the delete every service account's removal runs, and reads its
// project's listing until it no longer names the account.
func (p *Provider) DeletePrincipal(ctx context.Context, ids provider.Identifiers, pr provider.Principal, cutoff time.Time) error {
	if err := check(ids); err != nil {
		return err
	}
	project, rest, _ := strings.Cut(strings.TrimPrefix(pr.ID, "projects/"), "/")
	email, ok := strings.CutPrefix(rest, "serviceAccounts/")
	m := emailRe.FindStringSubmatch(email)
	if pr.Kind != IntegrationAccountKind || !strings.HasPrefix(pr.ID, "projects/") || !ok || m == nil || m[1] != project ||
		!slices.Contains(accountProjects(ids), project) {
		return fmt.Errorf("%w: the principal is no service account of the test or the integration project", ErrRefused)
	}
	if keep := accountPrincipal(project, email, cutoff).Keep; keep != "" {
		return fmt.Errorf("%w: the service account is kept: %s", ErrRefused, keep)
	}
	if err := p.remove(ctx, project, []string{"iam", "service-accounts", "delete", email}); err != nil {
		return err
	}
	return p.untilUnlisted(ctx, project, email)
}

// untilUnlisted polls project's service accounts until none is email, one
// PollInterval apart, or ctx ends.
func (p *Provider) untilUnlisted(ctx context.Context, project, email string) error {
	interval := p.interval()
	for {
		_, found, err := p.account(ctx, project, email)
		if err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("%w: %w", ErrNotDeleted, ctx.Err())
			}
			return fmt.Errorf("gcp: iam readback: %w", err)
		}
		if !found {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", ErrNotDeleted, ctx.Err())
		case <-time.After(interval):
		}
	}
}
