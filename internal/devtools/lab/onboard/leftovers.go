package onboard

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/pkg/client/api"
)

// ScenarioPrefix starts the name of everything a gherkin feature scenario
// creates on a deployed target, which then reads acc-<8 hex>-<name>. It is
// test/acceptance/internal/harness's scenarioPrefix.
const ScenarioPrefix = "acc-"

// RelyingPartyPrefix starts the name of each stack a cloud's
// credential-federation root trusts, fed-<cloud>-<relying party>, and of
// the integration a gherkin feature scenario creates for it: the trust
// names the stack exactly, so no scenario's prefix can go before it.
const RelyingPartyPrefix = "fed-"

// scenarios reports whether a gherkin feature scenario gave name.
func scenarios(name string) bool {
	return strings.HasPrefix(name, ScenarioPrefix) || strings.HasPrefix(name, RelyingPartyPrefix)
}

// keyFileLimit bounds a key file, which holds one ID and one secret.
const keyFileLimit = 4 << 10

// Leftovers lists, through the platform of c with the key in keyFile,
// every space below runSpace, and every stack, context, AWS and Azure
// integration in runSpace or below it, whose name starts with
// ScenarioPrefix or RelyingPartyPrefix: what a gherkin feature
// scenario created there and its cleanup did not delete. It returns each
// as its kind and name, sorted. A key file it cannot read, a
// refused exchange or a refused or malformed page fails, so a check that
// could not look never passes.
func Leftovers(ctx context.Context, c Config, keyFile, runSpace string) ([]string, error) {
	id, secret, err := readKeyFile(keyFile)
	if err != nil {
		return nil, err
	}
	b := c.browser()
	token, err := exchange(ctx, b, "leftover key exchange", id, secret)
	if err != nil {
		return nil, err
	}
	spaces, err := listSpaces(ctx, b, token)
	if err != nil {
		return nil, err
	}
	parent := map[string]string{}
	for _, s := range spaces {
		if s.ParentSpace != nil {
			parent[s.Id] = *s.ParentSpace
		}
	}
	var names []string
	for _, s := range spaces {
		if scenarios(s.Name) && below(parent, s.Id, runSpace) {
			names = append(names, "space "+s.Name)
		}
	}
	for _, k := range spacedKinds {
		items, err := listNamed(b, "leftover "+k.name+" list", func(cursor *string) (*http.Response, error) {
			return k.list(ctx, b, cursor, token)
		})
		if err != nil {
			return nil, err
		}
		for _, item := range items {
			if scenarios(item.Name) && (item.Space == runSpace || below(parent, item.Space, runSpace)) {
				names = append(names, k.name+" "+item.Name)
			}
		}
	}
	slices.Sort(names)
	return names, nil
}

// spacedKinds are the kinds that sit in a space and keep it from being
// deleted while they exist, each with its list route for the bearer of a
// token.
var spacedKinds = []struct {
	name string
	list func(ctx context.Context, b *browser, cursor *string, token string) (*http.Response, error)
}{
	{"stack", func(ctx context.Context, b *browser, cursor *string, token string) (*http.Response, error) {
		return b.api.Stacks(ctx, &api.StacksParams{Cursor: cursor}, bearer(token))
	}},
	{"context", func(ctx context.Context, b *browser, cursor *string, token string) (*http.Response, error) {
		return b.api.Contexts(ctx, &api.ContextsParams{Cursor: cursor}, bearer(token))
	}},
	{"azure integration", func(ctx context.Context, b *browser, cursor *string, token string) (*http.Response, error) {
		return b.api.AzureIntegrations(ctx, &api.AzureIntegrationsParams{Cursor: cursor}, bearer(token))
	}},
	{"aws integration", func(ctx context.Context, b *browser, cursor *string, token string) (*http.Response, error) {
		return b.api.AwsIntegrations(ctx, &api.AwsIntegrationsParams{Cursor: cursor}, bearer(token))
	}},
}

// below reports whether the space id lies under ancestor, following
// parent; a cycle, which no platform answers, ends the walk.
func below(parent map[string]string, id, ancestor string) bool {
	for range len(parent) {
		p, ok := parent[id]
		if !ok {
			return false
		}
		if p == ancestor {
			return true
		}
		id = p
	}
	return false
}

// listSpaces reads every page of the spaces the bearer of token may read.
func listSpaces(ctx context.Context, b *browser, token string) ([]api.Space, error) {
	const step = "leftover space list"
	var all []api.Space
	var cursor *string
	for {
		a, err := b.call(step, func() (*http.Response, error) {
			return b.api.Spaces(ctx, &api.SpacesParams{Cursor: cursor}, bearer(token))
		}, http.StatusOK)
		if err != nil {
			return nil, err
		}
		var page api.SpacePage
		if err := a.decode(step, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Items...)
		if page.NextCursor == nil || *page.NextCursor == "" {
			return all, nil
		}
		cursor = page.NextCursor
	}
}

// readKeyFile reads the ID and secret of a key file onboarding wrote.
func readKeyFile(path string) (id, secret string, err error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > keyFileLimit {
		return "", "", fmt.Errorf("%w %s: not a regular file of at most 4 KiB", ErrKeyFile, path)
	}
	raw, err := os.ReadFile(path) //nolint:gosec // a key file of the run's own onboarding directory
	if err != nil {
		return "", "", fmt.Errorf("%w %s: %w", ErrKeyFile, path, err)
	}
	var key struct {
		ID     string `json:"id"`
		Secret string `json:"secret"`
	}
	if json.Unmarshal(raw, &key) != nil || key.ID == "" || key.Secret == "" {
		return "", "", fmt.Errorf("%w %s: not a JSON object of a key's id and secret", ErrKeyFile, path)
	}
	return key.ID, key.Secret, nil
}
