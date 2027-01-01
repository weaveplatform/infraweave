package http

import (
	"context"
	"errors"
	"fmt"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/apisearch"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/strict"
)

// Webhooks is what the webhook operations call; *webhooks.Service is one.
type Webhooks interface {
	OwnedWebhooks
	AuditWebhooks
	Get(ctx context.Context, account kernel.AccountID, slug string) (webhooks.Webhook, error)
	Create(ctx context.Context, p kernel.Principal, in webhooks.Input) (webhooks.Webhook, error)
	Update(ctx context.Context, p kernel.Principal, slug string, expect kernel.Expect, in webhooks.Input) (webhooks.Webhook, error)
	Delete(ctx context.Context, p kernel.Principal, slug string, expect kernel.Expect) (webhooks.Webhook, error)
	SetHeaders(ctx context.Context, p kernel.Principal, slug string, headers []webhooks.Header) (webhooks.Webhook, error)
	DeleteHeaders(ctx context.Context, p kernel.Principal, slug string, names []string) (webhooks.Webhook, error)
	Search(ctx context.Context, p kernel.Principal, in search.Input) (search.Result[webhooks.Webhook], error)
	Suggest(ctx context.Context, p kernel.Principal, in search.SuggestionsInput) (search.Suggestions, error)
}

// webhookView is w as the API answers it. The deprecated secret is always
// empty.
func (s Server) webhookView(ctx context.Context, w webhooks.Webhook) (api.NamedWebhooksIntegration, error) {
	slugs, err := s.spaces.Slugs(ctx, w.Account)
	if err != nil {
		return api.NamedWebhooksIntegration{}, err //nolint:wrapcheck // the access domain names the read
	}
	return api.NamedWebhooksIntegration{
		Id: w.Slug, Ulid: w.ID.String(), Name: w.Name, Space: api.SpaceRef{Id: slugs[w.Space]}, Endpoint: w.Endpoint,
		Enabled: w.Enabled, RetryOnFailure: w.Retry, Labels: w.Labels, SecretHeaders: w.Headers, CreatedAt: unix(w.CreatedAt),
	}, nil
}

func webhookETag(w webhooks.Webhook) *string {
	tag := strict.ETag(w.Version)
	return &tag
}

func webhookInput(b api.NamedWebhooksIntegrationInput) webhooks.Input {
	return webhooks.Input{
		Name: b.Name, Space: b.Space, Endpoint: b.Endpoint, Enabled: b.Enabled, Labels: b.Labels, Secret: b.Secret,
		Retry: b.RetryOnFailure != nil && *b.RetryOnFailure,
	}
}

// NamedWebhooksIntegration answers one webhook.
func (s Server) NamedWebhooksIntegration(ctx context.Context, req api.NamedWebhooksIntegrationRequestObject) (api.NamedWebhooksIntegrationResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.webhooks.Get(ctx, p.AccountID, req.NamedWebhooksIntegrationId)
	if err != nil {
		return nil, webhookError(err)
	}
	v, err := s.webhookView(ctx, w)
	if err != nil {
		return nil, err
	}
	return api.NamedWebhooksIntegration200JSONResponse{Body: v, Headers: api.NamedWebhooksIntegration200ResponseHeaders{ETag: webhookETag(w)}}, nil
}

// NamedWebhooksIntegrationCreate creates a webhook in the space its body
// names.
func (s Server) NamedWebhooksIntegrationCreate(ctx context.Context, req api.NamedWebhooksIntegrationCreateRequestObject) (api.NamedWebhooksIntegrationCreateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.webhooks.Create(ctx, p, webhookInput(*req.Body))
	if err != nil {
		return nil, webhookError(err)
	}
	v, err := s.webhookView(ctx, w)
	if err != nil {
		return nil, err
	}
	return api.NamedWebhooksIntegrationCreate201JSONResponse{Body: v}, nil
}

// NamedWebhooksIntegrationUpdate replaces a webhook's settings.
func (s Server) NamedWebhooksIntegrationUpdate(ctx context.Context, req api.NamedWebhooksIntegrationUpdateRequestObject) (api.NamedWebhooksIntegrationUpdateResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.webhooks.Update(ctx, p, req.NamedWebhooksIntegrationId, strict.IfMatch(req.Params.IfMatch), webhookInput(*req.Body))
	if err != nil {
		return nil, webhookError(err)
	}
	v, err := s.webhookView(ctx, w)
	if err != nil {
		return nil, err
	}
	return api.NamedWebhooksIntegrationUpdate200JSONResponse{Body: v, Headers: api.NamedWebhooksIntegrationUpdate200ResponseHeaders{ETag: webhookETag(w)}}, nil
}

// NamedWebhooksIntegrationPatch changes the settings its merge patch names.
func (s Server) NamedWebhooksIntegrationPatch(ctx context.Context, req api.NamedWebhooksIntegrationPatchRequestObject) (api.NamedWebhooksIntegrationPatchResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	var patch map[string]any
	if req.Body != nil {
		patch = *req.Body
	}
	read := func() (api.NamedWebhooksIntegrationInput, int64, error) {
		w, err := s.webhooks.Get(ctx, p.AccountID, req.NamedWebhooksIntegrationId)
		if err != nil {
			return api.NamedWebhooksIntegrationInput{}, 0, err //nolint:wrapcheck // answered by webhookError
		}
		slugs, err := s.spaces.Slugs(ctx, p.AccountID)
		return api.NamedWebhooksIntegrationInput{
			Name: w.Name, Space: slugs[w.Space], Endpoint: w.Endpoint, Enabled: w.Enabled, Labels: w.Labels, RetryOnFailure: &w.Retry,
		}, w.Version, err //nolint:wrapcheck // the access domain names the read
	}
	write := func(body api.NamedWebhooksIntegrationInput, expect kernel.Expect) (webhooks.Webhook, error) {
		return s.webhooks.Update(ctx, p, req.NamedWebhooksIntegrationId, expect, webhookInput(body)) //nolint:wrapcheck // as above
	}
	w, err := strict.Apply(strict.IfMatch(req.Params.IfMatch), patch, read, write)
	if err != nil {
		return nil, webhookError(err)
	}
	v, err := s.webhookView(ctx, w)
	if err != nil {
		return nil, err
	}
	return api.NamedWebhooksIntegrationPatch200JSONResponse{Body: v, Headers: api.NamedWebhooksIntegrationPatch200ResponseHeaders{ETag: webhookETag(w)}}, nil
}

// NamedWebhooksIntegrationDelete deletes a webhook and answers it as it was.
func (s Server) NamedWebhooksIntegrationDelete(ctx context.Context, req api.NamedWebhooksIntegrationDeleteRequestObject) (api.NamedWebhooksIntegrationDeleteResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.webhooks.Delete(ctx, p, req.NamedWebhooksIntegrationId, strict.IfMatch(req.Params.IfMatch))
	if err != nil {
		return nil, webhookError(err)
	}
	v, err := s.webhookView(ctx, w)
	if err != nil {
		return nil, err
	}
	v.Deleted = true
	return api.NamedWebhooksIntegrationDelete200JSONResponse{Body: v}, nil
}

// NamedWebhooksIntegrationSetHeaders sets secret headers of a webhook.
func (s Server) NamedWebhooksIntegrationSetHeaders(
	ctx context.Context,
	req api.NamedWebhooksIntegrationSetHeadersRequestObject,
) (api.NamedWebhooksIntegrationSetHeadersResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.webhooks.SetHeaders(ctx, p, req.NamedWebhooksIntegrationId, headersOf((*api.StringMapInput)(req.Body)))
	if err != nil {
		return nil, webhookError(err)
	}
	v, err := s.webhookView(ctx, w)
	if err != nil {
		return nil, err
	}
	return api.NamedWebhooksIntegrationSetHeaders200JSONResponse{Body: v}, nil
}

// headersOf are the headers in names, none for nil.
func headersOf(in *api.StringMapInput) []webhooks.Header {
	if in == nil {
		return nil
	}
	headers := make([]webhooks.Header, 0, len(in.Entries))
	for _, e := range in.Entries {
		headers = append(headers, webhooks.Header{Name: e.Key, Value: crypt.NewValue([]byte(e.Value))})
	}
	return headers
}

// NamedWebhooksIntegrationDeleteHeaders removes secret headers of a webhook.
func (s Server) NamedWebhooksIntegrationDeleteHeaders(
	ctx context.Context,
	req api.NamedWebhooksIntegrationDeleteHeadersRequestObject,
) (api.NamedWebhooksIntegrationDeleteHeadersResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	w, err := s.webhooks.DeleteHeaders(ctx, p, req.NamedWebhooksIntegrationId, req.Body.HeaderKeys)
	if err != nil {
		return nil, webhookError(err)
	}
	v, err := s.webhookView(ctx, w)
	if err != nil {
		return nil, err
	}
	return api.NamedWebhooksIntegrationDeleteHeaders200JSONResponse{Body: v}, nil
}

// SearchNamedWebhooksIntegrations reads a page of the webhooks the caller
// may read.
func (s Server) SearchNamedWebhooksIntegrations(
	ctx context.Context,
	req api.SearchNamedWebhooksIntegrationsRequestObject,
) (api.SearchNamedWebhooksIntegrationsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	res, err := s.webhooks.Search(ctx, p, apisearch.Input(*req.Body))
	if err != nil {
		return nil, err //nolint:wrapcheck // the search's refusal is answered as it is
	}
	out := api.SearchNamedWebhooksIntegrationOutput{Edges: make([]api.NamedWebhooksIntegrationConnection, 0, len(res.Edges)), PageInfo: apisearch.PageInfo(res)}
	for _, e := range res.Edges {
		out.Edges = append(out.Edges, api.NamedWebhooksIntegrationConnection{Cursor: e.Cursor, Node: api.NamedWebhooksIntegrationRef{Id: e.Node.Slug}})
	}
	return api.SearchNamedWebhooksIntegrations200JSONResponse{Body: out}, nil
}

// SearchNamedWebhooksIntegrationsSuggestions lists the values a search may
// filter by.
func (s Server) SearchNamedWebhooksIntegrationsSuggestions(
	ctx context.Context,
	req api.SearchNamedWebhooksIntegrationsSuggestionsRequestObject,
) (api.SearchNamedWebhooksIntegrationsSuggestionsResponseObject, error) {
	p, err := principal(ctx)
	if err != nil {
		return nil, err
	}
	res, err := s.webhooks.Suggest(ctx, p, apisearch.SuggestionsInput(*req.Body))
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	return api.SearchNamedWebhooksIntegrationsSuggestions200JSONResponse{Body: apisearch.Suggestions(res)}, nil
}

// webhookError answers the service's refusals.
//
//nolint:wrapcheck // each is a problem, answered as it is
func webhookError(err error) error {
	if d, ok := errors.AsType[*webhooks.Denied](err); ok {
		p := problem.Forbidden.New(fmt.Sprintf("You may not perform %s here.", d.Action))
		p.Action = string(d.Action)
		return &problem.Error{Problem: p}
	}
	if n, ok := errors.AsType[*webhooks.NoSpace](err); ok {
		return problem.NotFound.Error(fmt.Sprintf("No space %q in this account.", n.Slug))
	}
	if u, ok := errors.AsType[*webhooks.Unverified](err); ok {
		return problem.WebhookVerificationFailed.Error("Nothing was saved: " + u.Error() + ".")
	}
	if t, ok := errors.AsType[*webhooks.Taken](err); ok {
		return problem.AlreadyExists.Error(t.Detail)
	}
	if errors.Is(err, accessapi.ErrNoSubject) {
		return problem.NotFound.Error("No such stack or module in this account.")
	}
	if errors.Is(err, webhooks.ErrNotFound) {
		return problem.NotFound.Error("No such webhook in this account.")
	}
	return err
}

// Spaces names the spaces webhooks live in; accessapi.Spaces is one.
type Spaces interface {
	Slugs(ctx context.Context, account kernel.AccountID) (map[kernel.ULID]string, error)
}

var _ Spaces = accessapi.Spaces(nil)
