package cloudhttp

import (
	"context"
	"errors"
	"fmt"
	"slices"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/cloud/core/integration"
	"github.com/weaveplatform/infraweave/internal/kernel"
	opapi "github.com/weaveplatform/infraweave/internal/platform/gen/operator"
	cursor "github.com/weaveplatform/infraweave/internal/platform/httpkit/page"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// contentsList names the organization contents list's cursors.
const contentsList = "organization-contents"

// OperatorServer is the domain's partial of the operator API's strict
// server: an organization's stacks and cloud integrations, which the
// operator lists across every account and deletes through the same
// deletions the API's account routes make. The operator authenticator
// admits operator principals alone, so every caller is one, and each
// deletion acts as it in the account that holds the stack or the
// integration.
type OperatorServer struct {
	svc      *integration.Service
	accounts accessapi.OrganizationAccounts
	deletes  stacksapi.StackDeletes
}

// NewOperatorServer returns the partial over svc, naming organizations'
// accounts through accounts and deleting stacks through deletes.
func NewOperatorServer(svc *integration.Service, accounts accessapi.OrganizationAccounts, deletes stacksapi.StackDeletes) OperatorServer {
	return OperatorServer{svc: svc, accounts: accounts, deletes: deletes}
}

// OrganizationContents lists a page of an organization's accounts, oldest
// first, each with every stack and cloud integration it holds.
func (s OperatorServer) OrganizationContents(ctx context.Context, req opapi.OrganizationContentsRequestObject) (opapi.OrganizationContentsResponseObject, error) {
	accounts, err := s.organization(ctx, req.Organization)
	if err != nil {
		return nil, err
	}
	if req.Params.Cursor != nil {
		c, err := cursor.Decode[string](contentsList, *req.Params.Cursor)
		if err != nil {
			return nil, err //nolint:wrapcheck // a problem, answered as it is
		}
		at := slices.IndexFunc(accounts, func(a accessapi.OrganizationAccount) bool { return a.ID.String() == c.ID })
		if at < 0 {
			//nolint:wrapcheck // as above
			return nil, problem.InvalidCursor.Error("The cursor's position is no account of the organization.")
		}
		accounts = accounts[at+1:]
	}
	n := int(kernel.PageLimit(req.Params.Limit))
	body := opapi.OrganizationContentsPage{Items: make([]opapi.AccountContents, 0, min(len(accounts), n))}
	for _, a := range accounts[:min(len(accounts), n)] {
		c, err := s.svc.Contents(ctx, a.ID)
		if err != nil {
			return nil, err //nolint:wrapcheck // each read names itself
		}
		body.Items = append(body.Items, contentsView(a, c))
	}
	if len(accounts) > n {
		last := accounts[n-1].ID.String()
		next, err := cursor.Encode(contentsList, kernel.Cursor[string]{Key: last, ID: last})
		if err != nil {
			return nil, err //nolint:wrapcheck // encoding a string cannot fail
		}
		body.NextCursor = &next
	}
	return opapi.OrganizationContents200JSONResponse{Body: body}, nil
}

// OrganizationStackDelete deletes the stack of the organization's account
// that holds it, without a destroy run, as the API's stack delete does.
func (s OperatorServer) OrganizationStackDelete(ctx context.Context, req opapi.OrganizationStackDeleteRequestObject) (opapi.OrganizationStackDeleteResponseObject, error) {
	accounts, err := s.organization(ctx, req.Organization)
	if err != nil {
		return nil, err
	}
	id, err := kernel.ParseULID(req.Stack)
	if err != nil {
		return nil, noStack(req.Organization, req.Stack)
	}
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	for _, a := range accounts {
		err := s.deletes.DeleteStack(ctx, a.ID, id, false, p.Login)
		switch inv, refused := errors.AsType[*kernel.Invalid](err); {
		case errors.Is(err, stacksapi.ErrNotFound):
			continue
		case refused:
			return nil, problem.InvalidState.Error(inv.Detail) //nolint:wrapcheck // a problem, answered as it is
		case errors.Is(err, stacksapi.ErrDeleting):
			//nolint:wrapcheck // as above
			return nil, problem.InvalidState.Error("The stack is being deleted; its destroy run ends before anything else deletes it.")
		case err != nil:
			return nil, err //nolint:wrapcheck // the stacks domain names the delete
		}
		return opapi.OrganizationStackDelete204Response{}, nil
	}
	return nil, noStack(req.Organization, req.Stack)
}

// OrganizationIntegrationDelete deletes the integration of the
// organization's account that holds it, as the API's delete of its kind
// does.
func (s OperatorServer) OrganizationIntegrationDelete(
	ctx context.Context,
	req opapi.OrganizationIntegrationDeleteRequestObject,
) (opapi.OrganizationIntegrationDeleteResponseObject, error) {
	accounts, err := s.organization(ctx, req.Organization)
	if err != nil {
		return nil, err
	}
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	for _, a := range accounts {
		in := p
		in.AccountID = a.ID
		err := s.svc.DeleteIntegration(ctx, in, string(req.Kind), req.Integration)
		if _, missing := errors.AsType[*integration.Missing](err); missing || errors.Is(err, integration.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, cloudError(err)
		}
		return opapi.OrganizationIntegrationDelete204Response{}, nil
	}
	//nolint:wrapcheck // a problem, answered as it is
	return nil, problem.NotFound.Error(fmt.Sprintf("No %s integration %q in the organization %q.",
		req.Kind, req.Integration, req.Organization))
}

// organization is the accounts of the organization slug; a 404 problem
// when no organization has it.
func (s OperatorServer) organization(ctx context.Context, slug string) ([]accessapi.OrganizationAccount, error) {
	accounts, ok, err := s.accounts(ctx, slug)
	switch {
	case err != nil:
		return nil, err
	case !ok:
		//nolint:wrapcheck // a problem, answered as it is
		return nil, problem.NotFound.Error(fmt.Sprintf("No organization %q.", slug))
	}
	return accounts, nil
}

// noStack is the 404 problem of a stack no account of the organization
// holds.
func noStack(org, stack string) error {
	//nolint:wrapcheck // a problem, answered as it is
	return problem.NotFound.Error(fmt.Sprintf("No stack %q in the organization %q.", stack, org))
}

// contentsView is a's contents in the operator API's shape.
func contentsView(a accessapi.OrganizationAccount, c integration.Contents) opapi.AccountContents {
	out := opapi.AccountContents{
		Id: a.ID.String(), Slug: a.Slug, Name: a.Name,
		Stacks:       make([]opapi.ContentItem, 0, len(c.Stacks)),
		Integrations: make([]opapi.ContentItem, 0, len(c.AWS)+len(c.Azure)+len(c.GCP)),
	}
	for _, st := range c.Stacks {
		out.Stacks = append(out.Stacks, opapi.ContentItem{Kind: opapi.ContentItemKindStack, Id: st.ID.String(), Name: st.Name})
	}
	for _, i := range c.AWS {
		out.Integrations = append(out.Integrations, opapi.ContentItem{Kind: opapi.ContentItemKindAws, Id: i.ID.String(), Name: i.Name})
	}
	for _, i := range c.Azure {
		out.Integrations = append(out.Integrations, opapi.ContentItem{Kind: opapi.ContentItemKindAzure, Id: i.ID.String(), Name: i.Name})
	}
	for _, g := range c.GCP {
		out.Integrations = append(out.Integrations, opapi.ContentItem{
			Kind: opapi.ContentItemKindGcp, Id: g.Stack.ID.String(), Name: g.Integration.ServiceAccountEmail,
		})
	}
	return out
}
