package sdk

import (
	"context"
	"errors"
	"net/http"

	"github.com/weaveplatform/infraweave/pkg/client/operator"
)

// ErrNoPage is a list answer that is neither an error nor a page.
var ErrNoPage = errors.New("sdk: the answer holds no page")

// Organizations is the Page of the operator API's organizations, for
// Iterate.
func (c *Client) Organizations() Page[operator.Organization] {
	return func(ctx context.Context, cursor *string) ([]operator.Organization, *string, error) {
		r, err := c.Operator.OrganizationsWithResponse(ctx, &operator.OrganizationsParams{Cursor: cursor})
		if err == nil {
			err = Check(r.HTTPResponse, r.Body)
		}
		if err != nil {
			return nil, nil, err
		}
		if r.JSON200 == nil {
			return nil, nil, ErrNoPage
		}
		return r.JSON200.Items, r.JSON200.NextCursor, nil
	}
}

// OrganizationContents is the Page of what the organization org's
// accounts hold, each account with its stacks and its AWS, Azure and
// Google Cloud integrations, limit accounts a page, or the server's
// default when limit is 0.
func (c *Client) OrganizationContents(org string, limit int32) Page[operator.AccountContents] {
	return func(ctx context.Context, cursor *string) ([]operator.AccountContents, *string, error) {
		params := &operator.OrganizationContentsParams{Cursor: cursor}
		if limit > 0 {
			params.Limit = &limit
		}
		r, err := c.Operator.OrganizationContentsWithResponse(ctx, org, params)
		if err == nil {
			err = Check(r.HTTPResponse, r.Body)
		}
		if err != nil {
			return nil, nil, err
		}
		if r.JSON200 == nil {
			return nil, nil, ErrNoPage
		}
		return r.JSON200.Items, r.JSON200.NextCursor, nil
	}
}

// DeleteOrganizationItem deletes the item of org's contents that kind, a
// ContentItem's Kind, and id name: a stack, or an integration of that
// kind, as the operator API's deletions do. It answers nil for the deletion's 204; a refusal, a 404 for
// what is already gone among them, is its problem.
func (c *Client) DeleteOrganizationItem(ctx context.Context, org, kind, id string) error {
	if operator.ContentItemKind(kind) == operator.ContentItemKindStack {
		r, err := c.Operator.OrganizationStackDeleteWithResponse(ctx, org, id)
		if err != nil {
			return err //nolint:wrapcheck // the generated client's own
		}
		return deleted(r.HTTPResponse, r.Body)
	}
	r, err := c.Operator.OrganizationIntegrationDeleteWithResponse(ctx, org, operator.OrganizationIntegrationDeleteParamsKind(kind), id)
	if err != nil {
		return err //nolint:wrapcheck // the generated client's own
	}
	return deleted(r.HTTPResponse, r.Body)
}

// deleted is nil for the 204 of a deletion, and the answer's error for
// any other.
func deleted(resp *http.Response, body []byte) error {
	if err := Check(resp, body); err != nil || resp.StatusCode == http.StatusNoContent {
		return err
	}
	return &HTTPError{Status: resp.StatusCode, Body: body}
}
