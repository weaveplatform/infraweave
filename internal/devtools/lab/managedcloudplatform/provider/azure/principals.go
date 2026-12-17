package azure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

const (
	// OperatorPrincipalKey is the identifier that names the object ID of the
	// operator application's service principal, which the runs' servers
	// sign in as to create integrations' Entra applications. The owners an
	// application lists are matched on object ID alone: the reaper's
	// directory role reads applications, not service principals, so Graph
	// names no other property of an owner. The reaper's sweep requires it; a
	// run needs none.
	OperatorPrincipalKey = "operator_principal_id"
	// GraphURL is Microsoft Graph's v1.0 endpoint, when Provider.Graph names
	// none.
	GraphURL = "https://graph.microsoft.com/v1.0"
	// ApplicationKind is the kind of an Entra application the sweep lists.
	ApplicationKind = "graph:application"
	// SoftDeleted is what Graph's delete leaves of an application: the
	// reaper's directory role holds no permanent delete.
	SoftDeleted = "soft-deleted: the application stays in the tenant's deleted items for 30 days"
	// IntegrationPrefix starts the display name the product gives an
	// integration's Entra application, infraweave-<account>-<integration>.
	// It must match core.DisplayName of internal/cloud.
	IntegrationPrefix = "infraweave-"
	// graphBound bounds one Graph request.
	graphBound = 30 * time.Second
	// maxGraphBody bounds what one Graph answer is read to: a page of 999
	// applications' three fields is far smaller.
	maxGraphBody = 16 << 20
	// servicePrincipalType is the OData type of an owner that is a service
	// principal, which an application's owning application signs in as.
	servicePrincipalType = "#microsoft.graph.servicePrincipal"
)

// errNoOperator is returned by the sweep for identifiers that name no
// operator application: without it, no application's owner can be told
// apart, and nothing is deleted.
var errNoOperator = errors.New("the identifiers name no operator application")

var _ provider.PrincipalSweeper = (*Provider)(nil)

// application is an Entra application as Graph lists it.
type application struct {
	ID              string    `json:"id"`
	DisplayName     string    `json:"displayName"`
	CreatedDateTime time.Time `json:"createdDateTime"`
}

func (a application) principal() provider.Principal {
	return provider.Principal{Kind: ApplicationKind, ID: a.ID, Name: a.DisplayName, CreatedAt: a.CreatedDateTime, Deletion: SoftDeleted}
}

// owner is a directory object that owns an application.
type owner struct {
	Type string `json:"@odata.type"` //nolint:tagliatelle // Graph's annotation
	ID   string `json:"id"`
}

// graphSession is one sweep's token and the endpoint it calls.
type graphSession struct {
	p     *Provider
	base  string
	token string
}

// graph signs in to Microsoft Graph through the CLI's sign-in, which in the
// reaper's job is its own identity's.
func (p *Provider) graph(ctx context.Context) (*graphSession, error) {
	var token struct {
		AccessToken string `json:"accessToken"`
	}
	if err := p.readJSON(ctx, &token, "az", "account", "get-access-token", "--resource-type", "ms-graph", "--output", "json"); err != nil {
		return nil, err
	}
	if token.AccessToken == "" {
		return nil, fmt.Errorf("%w: az account get-access-token answered no token", provider.ErrUnavailable)
	}
	base := p.Graph
	if base == "" {
		base = GraphURL
	}
	return &graphSession{p: p, base: strings.TrimSuffix(base, "/"), token: token.AccessToken}, nil
}

// get reads target into v: false when Graph answers 404. A link that leaves
// the endpoint is refused, so the token reaches Graph alone.
func (g *graphSession) get(ctx context.Context, target string, v any) (bool, error) {
	status, body, err := g.do(ctx, http.MethodGet, target)
	switch {
	case err != nil:
		return false, err
	case status == http.StatusNotFound:
		return false, nil
	case status != http.StatusOK:
		return false, graphError(http.MethodGet, status, body)
	}
	if err := json.Unmarshal(body, v); err != nil {
		return false, fmt.Errorf("%w: microsoft graph answered malformed JSON", provider.ErrUnavailable)
	}
	return true, nil
}

func (g *graphSession) do(ctx context.Context, method, target string) (int, []byte, error) {
	if !strings.HasPrefix(target, g.base+"/") {
		return 0, nil, fmt.Errorf("%w: microsoft graph links outside its endpoint", provider.ErrUnavailable)
	}
	ctx, cancel := context.WithTimeout(ctx, graphBound)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Accept", "application/json")
	client := g.p.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: microsoft graph %s: %w", provider.ErrUnavailable, method, g.p.Redactor.ScrubError(err))
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxGraphBody))
	if err != nil {
		return 0, nil, fmt.Errorf("%w: microsoft graph %s: %w", provider.ErrUnavailable, method, err)
	}
	return resp.StatusCode, body, nil
}

// graphError names a failed call's status and Graph's error code, never
// its message, which may quote what the request named.
func graphError(method string, status int, body []byte) error {
	var answer struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(body, &answer)
	return fmt.Errorf("%w: microsoft graph %s answered %d %s", provider.ErrUnavailable, method, status, answer.Error.Code)
}

// list reads every page of the collection target names, from its first
// link through each @odata.nextLink, into each.
func list[T any](ctx context.Context, g *graphSession, target string, each func(T)) error {
	for target != "" {
		var page struct {
			Value    []T    `json:"value"`
			NextLink string `json:"@odata.nextLink"` //nolint:tagliatelle // Graph's annotation
		}
		found, err := g.get(ctx, target, &page)
		if err != nil {
			return err
		}
		if !found {
			return fmt.Errorf("%w: microsoft graph has no collection %s", provider.ErrUnavailable, target)
		}
		for _, v := range page.Value {
			each(v)
		}
		target = page.NextLink
	}
	return nil
}

func (g *graphSession) application(id string) string {
	return g.base + "/applications/" + url.PathEscape(id)
}

// owners are the owners of the application id.
func (g *graphSession) owners(ctx context.Context, id string) ([]owner, error) {
	var out []owner
	err := list(ctx, g, g.application(id)+"/owners?$select=id", func(o owner) { out = append(out, o) })
	return out, err
}

// operatorOf is the object ID of the operator application's service
// principal the identifiers name.
func (p *Provider) operatorOf(ids provider.Identifiers) (string, error) {
	if err := p.check(ids); err != nil {
		return "", err
	}
	operator := ids[OperatorPrincipalKey]
	if operator == "" {
		return "", fmt.Errorf("azure: %w: %w", provider.ErrIdentifiers, errNoOperator)
	}
	return operator, nil
}

// keep is why the filter keeps a: its name lacks IntegrationPrefix, it was
// created at no time Graph names or after cutoff, or its owners, which are
// read only when the rest admits it, do not include the service principal
// of the operator application. Empty is that the filter admits it.
func (g *graphSession) keep(ctx context.Context, a application, operator string, cutoff time.Time) (string, error) {
	switch {
	case !strings.HasPrefix(a.DisplayName, IntegrationPrefix):
		return provider.KeepName, nil
	case a.CreatedDateTime.IsZero():
		return provider.KeepUndated, nil
	case a.CreatedDateTime.After(cutoff):
		return provider.KeepRecent, nil
	}
	owners, err := g.owners(ctx, a.ID)
	if err != nil {
		return "", err
	}
	for _, o := range owners {
		if o.Type == servicePrincipalType && strings.EqualFold(o.ID, operator) {
			return "", nil
		}
	}
	return provider.KeepOwner, nil
}

// Principals lists every Entra application of the tenant and keeps each
// one whose display name lacks IntegrationPrefix, that was created after
// cutoff or at no time Graph names, or that the operator application does
// not own. Reading every application needs the reaper's directory role's
// microsoft.directory/applications/standard/read, and reading owners its
// microsoft.directory/applications/owners/read. A property the role does
// not let Graph return reads as absent, which the filter keeps.
func (p *Provider) Principals(ctx context.Context, ids provider.Identifiers, cutoff time.Time) ([]provider.Principal, error) {
	operator, err := p.operatorOf(ids)
	if err != nil {
		return nil, err
	}
	g, err := p.graph(ctx)
	if err != nil {
		return nil, err
	}
	var apps []application
	if err := list(ctx, g, g.base+"/applications?$select=id,displayName,createdDateTime&$top=999", func(a application) {
		apps = append(apps, a)
	}); err != nil {
		return nil, err
	}
	out := make([]provider.Principal, 0, len(apps))
	for _, a := range apps {
		pr := a.principal()
		if pr.Keep, err = g.keep(ctx, a, operator, cutoff); err != nil {
			return nil, err
		}
		out = append(out, pr)
	}
	return out, nil
}

// DeletePrincipal reads the application pr names again and deletes it only
// when the filter still admits it, then reads it back every PollInterval
// until Graph answers 404 or ctx ends. One already gone is deleted. The
// delete is Graph's soft delete: the application waits in the tenant's
// deleted items for 30 days, and the reaper's role holds no permission to
// delete it permanently, so the sweep never calls deletedItems.
func (p *Provider) DeletePrincipal(ctx context.Context, ids provider.Identifiers, pr provider.Principal, cutoff time.Time) error {
	operator, err := p.operatorOf(ids)
	if err != nil {
		return err
	}
	if pr.Kind != ApplicationKind || !uuid.MatchString(pr.ID) {
		return fmt.Errorf("%w: the principal is no Entra application's object ID", ErrRefused)
	}
	g, err := p.graph(ctx)
	if err != nil {
		return err
	}
	target := g.application(pr.ID) + "?$select=id,displayName,createdDateTime"
	var a application
	found, err := g.get(ctx, target, &a)
	if err != nil || !found {
		return err
	}
	keep, err := g.keep(ctx, a, operator, cutoff)
	if err != nil {
		return err
	}
	if keep != "" {
		return fmt.Errorf("%w: the application is kept: %s", ErrRefused, keep)
	}
	status, body, err := g.do(ctx, http.MethodDelete, g.application(pr.ID))
	switch {
	case err != nil:
		return err
	case status != http.StatusNoContent && status != http.StatusNotFound:
		return graphError(http.MethodDelete, status, body)
	}
	poll := p.PollInterval
	if poll <= 0 {
		poll = PollInterval
	}
	return until(ctx, poll, func() (bool, error) {
		var again application
		found, err := g.get(ctx, target, &again)
		return !found, err
	})
}
