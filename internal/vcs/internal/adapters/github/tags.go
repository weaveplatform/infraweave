package github

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// tagQuery orders tags by date, which the REST list does not: it answers
// them by name, so the newest of a repository with more than one page of
// them could be on any page.
//
// ref: https://docs.github.com/en/graphql/reference/enums#reforderfield
const tagQuery = `query($owner:String!,$name:String!,$first:Int!){repository(owner:$owner,name:$name){` +
	`refs(refPrefix:"refs/tags/",first:$first,orderBy:{field:TAG_COMMIT_DATE,direction:DESC}){` +
	`nodes{name target{oid ... on Tag{target{oid}}}}}}}`

// Tags implements port.Tagger.
func (p *Provider) Tags(ctx context.Context, repo port.Repository, limit int) ([]port.Tag, error) {
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	a, id, err := p.installationOf(ctx, repo)
	if err != nil {
		return nil, err
	}
	c := p.installationFor(a, id, TagRead)
	endpoint, _ := url.Parse(a.host.api) //nolint:errcheck // hostOf validates it
	endpoint.Path = commentGraphQLPath(endpoint.Path)
	req, err := c.NewRequest(ctx, http.MethodPost, endpoint.String(), map[string]any{
		"query": tagQuery, "variables": map[string]any{"owner": repo.Namespace, "name": repo.Name, "first": limit},
	})
	if err != nil {
		return nil, classify(err, "tags")
	}
	type object struct {
		OID string `json:"oid"`
	}
	var out struct {
		Data struct {
			Repository *struct {
				Refs struct {
					Nodes []struct {
						Name   string `json:"name"`
						Target struct {
							object
							Target object `json:"target"`
						} `json:"target"`
					} `json:"nodes"`
				} `json:"refs"`
			} `json:"repository"`
		} `json:"data"`
		Errors []graphQLFailure `json:"errors"`
	}
	resp, err := c.Do(req, &out)
	if err != nil {
		return nil, classify(err, "tags")
	}
	if len(out.Errors) > 0 {
		return nil, tagFailure(resp.Rate.Reset.Time, out.Errors)
	}
	if out.Data.Repository == nil {
		return nil, fmt.Errorf("%w: github: tags of %s/%s", port.ErrNotFound, repo.Namespace, repo.Name)
	}
	tags := make([]port.Tag, 0, len(out.Data.Repository.Refs.Nodes))
	for _, node := range out.Data.Repository.Refs.Nodes {
		tag := port.Tag{Name: node.Name, Commit: node.Target.OID}
		if peeled := node.Target.Target.OID; peeled != "" {
			tag.Commit = peeled
		}
		tags = append(tags, tag)
	}
	return tags, nil
}

// graphQLFailure is an error a GraphQL answer carries on a 200.
type graphQLFailure struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// tagFailure is failures as classify names a REST refusal, with GitHub's
// messages; reset is when the call's rate limit lifts, a minute from now
// when GitHub names none.
//
// ref: https://docs.github.com/en/graphql/overview/rate-limits-and-query-limits-for-the-graphql-api
func tagFailure(reset time.Time, failures []graphQLFailure) error {
	messages := make([]string, 0, len(failures))
	var kind error = kernel.ErrUnavailable
	for _, f := range failures {
		messages = append(messages, f.Message)
		switch f.Type {
		case "RATE_LIMITED":
			if reset.IsZero() {
				reset = time.Now().Add(time.Minute)
			}
			return &port.RateLimited{Reset: reset}
		case "NOT_FOUND":
			kind = port.ErrNotFound
		case "FORBIDDEN":
			kind = ErrCredential
		}
	}
	return fmt.Errorf("%w: github: tags: %w", kind,
		&kernel.ProviderFailure{Provider: providerName, Status: http.StatusOK, Message: strings.Join(messages, "; ")})
}

var _ port.Tagger = (*Provider)(nil)
