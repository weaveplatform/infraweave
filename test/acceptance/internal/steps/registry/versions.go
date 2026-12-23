package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// versionSteps keep the module versions a scenario releases and read the
// members of a version that a scenario cannot state as a literal.
type versionSteps struct{ w *harness.World }

func (s *versionSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^the answer's id is kept as the version "(\w+)"$`, s.keep)
	sc.Step(`^the answer's metadataParsingRun is kept as the run "(\w+)", and its commit's message as "(\w+)"$`, s.keepParseRun)
	sc.Step(`^the answer's (triggeredBy|yankedBy) is the login of the (\w+) key$`, s.login)
	sc.Step(`^the answer lists the versions "([^"]*)"$`, s.lists)
	sc.Step(`^the answer lists the version "([^"]+)" as "([A-Z]+)"$`, s.listsAs)
	sc.Step(`^the versions' next cursor is kept as "(\w+)"$`, s.keepCursor)
	sc.Step(`^the problem's detail names '([^']+)'$`, s.detailNames)
	sc.Step(`^token "(\w+)" eventually reads the version "(\w+)" of "([^"]+)" as "([A-Z]+)" through ([AB])$`, s.eventually)
	sc.Step(`^token "(\w+)" eventually lists the version "([\w.-]+)" of "([^"]+)" at the commit "(\w+)" with no triggeredBy, `+
		`kept as the version "(\w+)", through ([AB])$`, s.eventuallyListed)
	sc.Step(`^the answer's ([\w.]+) lists the (name|path) "([^"]+)"$`, s.listsMember)
	sc.Step(`^the login of the (\w+) key is kept as "(\w+)"$`, s.keepLogin)
	sc.Step(`^token "(\w+)" searches the versions of "([^"]+)" with '([^']*)' through ([AB])$`, s.search)
	sc.Step(`^the answer's edges are the versions "([^"]*)"$`, s.edges)
	sc.Step(`^token "(\w+)" searching the versions of "([^"]+)"(?: where '([^']*)')?(?: by (\w+)( descending)?)? `+
		`through ([AB]) in pages of (\d+) finds "([^"]*)" forwards and back$`, s.searches)
	sc.Step(`^token "(\w+)" asks which fields search the versions of "([^"]+)"(?: with '([^']*)')? through ([AB])$`, s.suggest)
	harness.ProcessOnly(sc, `^the outbox holds the version "(\w+)"'s module_version events of the states "([A-Z,]*)"$`, s.outcomes)
	sc.Step(`^the answer names the search fields "([^"]*)"$`, s.fields)
}

// outcomes compares the states of the module_version events the outbox holds
// of the version kept as key, oldest first, with states.
func (s *versionSteps) outcomes(ctx context.Context, key, states string) error {
	var got string
	if err := s.w.Row(ctx, `SELECT coalesce(string_agg(document->'version'->>'state', ',' ORDER BY occurred_at), '')
		FROM events WHERE account_id = $1 AND kind = 'module_version' AND subject_kind = 'version' AND subject_id = $2`,
		[]any{harness.UUIDOf(harness.AccountAdmin.Account), s.w.IDs[key]}, &got); err != nil {
		return err //nolint:wrapcheck // names the query
	}
	if got != states {
		return fmt.Errorf("%w: the outbox holds events of the version %s in the states %q, want %q", harness.ErrStep, key, got, states)
	}
	return nil
}

// keepLogin keeps the login of the tenant's key, its ID, as {name}.
func (s *versionSteps) keepLogin(ctx context.Context, tenant, name string) error {
	t, err := s.w.Tenant(ctx, tenant)
	if err != nil {
		return err //nolint:wrapcheck // the harness names the tenant
	}
	s.w.IDs[name] = t.Key
	return nil
}

// search sends the search input in, with each {name} resolved, for
// module's versions with token.
func (s *versionSteps) search(ctx context.Context, token, module, in, replica string) error {
	target := "/api/v1/modules/" + module + "/search-module-versions?input=" + url.QueryEscape(s.w.Resolve(in))
	r, err := s.w.Do(ctx, replica, token, http.MethodGet, target, nil)
	if err != nil && r.Status == 0 {
		return err //nolint:wrapcheck // the harness names the request
	}
	return nil
}

// suggest asks for the fields that search module's versions, under the
// suggestions input in, {} when empty.
func (s *versionSteps) suggest(ctx context.Context, token, module, in, replica string) error {
	if in == "" {
		in = "{}"
	}
	target := "/api/v1/modules/" + module + "/search-module-versions-suggestions?input=" + url.QueryEscape(s.w.Resolve(in))
	r, err := s.w.Do(ctx, replica, token, http.MethodGet, target, nil)
	if err != nil && r.Status == 0 {
		return err //nolint:wrapcheck // the harness names the request
	}
	return nil
}

// versionSearch is the members of a page of a version search the steps
// read.
type versionSearch struct {
	Edges []struct {
		Node struct {
			Number string `json:"number"`
		} `json:"node"`
	} `json:"edges"`
	PageInfo struct {
		StartCursor     string `json:"startCursor"`
		EndCursor       string `json:"endCursor"`
		HasNextPage     bool   `json:"hasNextPage"`
		HasPreviousPage bool   `json:"hasPreviousPage"`
	} `json:"pageInfo"`
}

func (p versionSearch) numbers() []string {
	out := make([]string, len(p.Edges))
	for i, e := range p.Edges {
		out[i] = e.Node.Number
	}
	return out
}

// lastSearch is the last answer as a versionSearch.
func (s *versionSteps) lastSearch() (versionSearch, error) {
	var p versionSearch
	r := s.w.Last()
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &p) != nil {
		return versionSearch{}, fmt.Errorf("%w: not a version search: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	return p, nil
}

// edges checks the numbers of the search's versions, in order.
func (s *versionSteps) edges(want string) error {
	p, err := s.lastSearch()
	if err != nil {
		return err
	}
	if got, w := p.numbers(), s.w.SlugList(want); !slices.Equal(got, w) {
		return fmt.Errorf("%w: the search found %v, want %v", harness.ErrStep, got, w)
	}
	return nil
}

// searches pages through module's versions with token, n at a time,
// under the predicates where names, in the order by names: forwards from
// the first page by each endCursor, then backwards from the last by each
// startCursor. Both ways find want's numbers in order, and every page is
// full but the one read last.
func (s *versionSteps) searches(ctx context.Context, token, module, where, by, desc, replica string, n int, want string) error {
	base := map[string]any{"first": n}
	if where != "" {
		base["predicates"] = json.RawMessage(s.w.Resolve(where))
	}
	if by != "" {
		order := map[string]any{"field": by}
		if desc != "" {
			order["direction"] = "DESC"
		}
		base["orderBy"] = []any{order}
	}
	read := func(extra map[string]any) (versionSearch, error) {
		in := map[string]any{}
		maps.Copy(in, base)
		maps.Copy(in, extra)
		raw, err := json.Marshal(in)
		if err != nil {
			return versionSearch{}, fmt.Errorf("%w: %w", harness.ErrStep, err)
		}
		if err := s.search(ctx, token, module, string(raw), replica); err != nil {
			return versionSearch{}, err
		}
		return s.lastSearch()
	}
	w := s.w.SlugList(want)
	got, extra := []string{}, map[string]any{}
	for i := 0; ; i++ {
		p, err := read(extra)
		if err != nil {
			return err
		}
		got = append(got, p.numbers()...)
		if !p.PageInfo.HasNextPage {
			break
		}
		if len(p.Edges) != n || i == 20 {
			return fmt.Errorf("%w: page %d forwards holds %d versions", harness.ErrStep, i, len(p.Edges))
		}
		extra = map[string]any{"after": p.PageInfo.EndCursor, "requestedPage": "NEXT"}
	}
	if !slices.Equal(got, w) {
		return fmt.Errorf("%w: forwards the search found %v, want %v", harness.ErrStep, got, w)
	}
	got, extra = []string{}, map[string]any{"requestedPage": "LAST"}
	for i := 0; ; i++ {
		p, err := read(extra)
		if err != nil {
			return err
		}
		got = append(p.numbers(), got...)
		if !p.PageInfo.HasPreviousPage {
			break
		}
		if len(p.Edges) != n || i == 20 {
			return fmt.Errorf("%w: page %d backwards holds %d versions", harness.ErrStep, i, len(p.Edges))
		}
		extra = map[string]any{"after": p.PageInfo.StartCursor, "requestedPage": "PREVIOUS"}
	}
	if !slices.Equal(got, w) {
		return fmt.Errorf("%w: backwards the search found %v, want %v", harness.ErrStep, got, w)
	}
	return nil
}

// fields checks the suggestions' fields, in order, each written as its
// name, then its type when it has one, then orderable and filterable
// when it is, joined with colons.
func (s *versionSteps) fields(want string) error {
	var out struct {
		Fields []struct {
			Name       string  `json:"name"`
			Type       *string `json:"type"`
			Orderable  bool    `json:"orderable"`
			Filterable bool    `json:"filterable"`
		} `json:"fields"`
	}
	r := s.w.Last()
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &out) != nil {
		return fmt.Errorf("%w: not suggestions: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	got := make([]string, len(out.Fields))
	for i, f := range out.Fields {
		parts := []string{f.Name}
		if f.Type != nil {
			parts = append(parts, *f.Type)
		}
		if f.Orderable {
			parts = append(parts, "orderable")
		}
		if f.Filterable {
			parts = append(parts, "filterable")
		}
		got[i] = strings.Join(parts, ":")
	}
	if w := s.w.SlugList(want); !slices.Equal(got, w) {
		return fmt.Errorf("%w: the search fields are %v, want %v", harness.ErrStep, got, w)
	}
	return nil
}

// listsMember checks that the list at the last answer's dotted path at
// holds an object whose member is value.
func (s *versionSteps) listsMember(at, member, value string) error {
	r := s.w.Last()
	var g any
	if err := json.Unmarshal(r.Body, &g); err != nil {
		return fmt.Errorf("%w: not JSON: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	walked := []string{}
	for key := range strings.SplitSeq(at, ".") {
		walked = append(walked, key)
		obj, _ := g.(map[string]any)
		if g = obj[key]; g == nil {
			return fmt.Errorf("%w: the answer's %s is null: %d %s", harness.ErrStep, strings.Join(walked, "."), r.Status, r.Body)
		}
	}
	items, _ := g.([]any)
	for _, item := range items {
		if obj, _ := item.(map[string]any); obj[member] == value {
			return nil
		}
	}
	return fmt.Errorf("%w: the answer's %s lists no %s %q: %s", harness.ErrStep, at, member, value, r.Body)
}

// eventually reads module's version name until its state is state; the
// archive job that moves it runs after the release answers.
func (s *versionSteps) eventually(ctx context.Context, token, name, module, state, replica string) error {
	target := "/api/v1/modules/" + module + "/version?id=" + s.w.IDs[name]
	return deps.Eventually(ctx, "version "+name+" to be "+state, func(ctx context.Context) (bool, error) {
		r, err := s.w.Do(ctx, replica, token, http.MethodGet, target, nil)
		if err != nil {
			return false, err //nolint:wrapcheck // the harness names the request
		}
		var v struct {
			State string `json:"state"`
		}
		if r.Status != http.StatusOK || json.Unmarshal(r.Body, &v) != nil || v.State != state {
			return false, fmt.Errorf("%w: version %s is not %s: %d %s", harness.ErrStep, name, state, r.Status, r.Body)
		}
		return true, nil
	})
}

// detailNames checks that the problem's detail holds want, with each
// {name} resolved, for a detail that quotes with double quotes.
func (s *versionSteps) detailNames(want string) error {
	r := s.w.Last()
	var p struct {
		Detail string `json:"detail"`
	}
	want = s.w.Resolve(want)
	if json.Unmarshal(r.Body, &p) != nil || !strings.Contains(p.Detail, want) {
		return fmt.Errorf("%w: the problem's detail does not name %q: %d %s", harness.ErrStep, want, r.Status, r.Body)
	}
	return nil
}

// versionPage is the members of a page of versions the steps read.
type versionPage struct {
	Items []struct {
		Number string `json:"number"`
		State  string `json:"state"`
	} `json:"items"`
	NextCursor *string `json:"nextCursor"`
}

// page is the last answer as a versionPage.
func (s *versionSteps) page() (versionPage, error) {
	var p versionPage
	r := s.w.Last()
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &p) != nil {
		return versionPage{}, fmt.Errorf("%w: not a page of versions: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	return p, nil
}

// lists checks the numbers of the page's versions, in order.
func (s *versionSteps) lists(want string) error {
	p, err := s.page()
	if err != nil {
		return err
	}
	got := make([]string, len(p.Items))
	for i, v := range p.Items {
		got[i] = v.Number
	}
	if w := s.w.SlugList(want); !slices.Equal(got, w) {
		return fmt.Errorf("%w: the page lists %v, want %v", harness.ErrStep, got, w)
	}
	return nil
}

// listsAs checks that the page lists number in state.
func (s *versionSteps) listsAs(number, state string) error {
	p, err := s.page()
	if err != nil {
		return err
	}
	for _, v := range p.Items {
		if v.Number == number && v.State == state {
			return nil
		}
	}
	return fmt.Errorf("%w: the page lists no %s %s: %+v", harness.ErrStep, state, number, p.Items)
}

// keepCursor keeps the page's next cursor as {name}.
func (s *versionSteps) keepCursor(name string) error {
	p, err := s.page()
	if err != nil {
		return err
	}
	if p.NextCursor == nil {
		return fmt.Errorf("%w: the page has no next cursor", harness.ErrStep)
	}
	s.w.IDs[name] = url.QueryEscape(*p.NextCursor)
	return nil
}

// member is the last answer's top-level member name as a string.
func (s *versionSteps) member(name string) (string, error) {
	r := s.w.Last()
	var body map[string]any
	if err := json.Unmarshal(r.Body, &body); err != nil {
		return "", fmt.Errorf("%w: not a version: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	v, ok := body[name].(string)
	if !ok {
		return "", fmt.Errorf("%w: %s is no string: %d %s", harness.ErrStep, name, r.Status, r.Body)
	}
	return v, nil
}

// keepParseRun keeps the ID of the run that parses the answered version
// as {run}, and the message of the version's commit, which titles that
// run, as {message}.
func (s *versionSteps) keepParseRun(run, message string) error {
	r := s.w.Last()
	var body struct {
		MetadataParsingRun *struct {
			ID string `json:"id"`
		} `json:"metadataParsingRun"`
		Commit struct {
			Message string `json:"message"`
		} `json:"commit"`
	}
	if err := json.Unmarshal(r.Body, &body); err != nil || body.MetadataParsingRun == nil || body.MetadataParsingRun.ID == "" {
		return fmt.Errorf("%w: the version names no PARSE run: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	s.w.IDs[run], s.w.IDs[message] = body.MetadataParsingRun.ID, body.Commit.Message
	return nil
}

// keep keeps the answered version's ID as {name}.
func (s *versionSteps) keep(name string) error {
	id, err := s.member("id")
	if err != nil {
		return err
	}
	s.w.IDs[name] = id
	return nil
}

// login checks that member names the tenant's key, whose ID is the login
// an API key's session records.
func (s *versionSteps) login(ctx context.Context, member, tenant string) error {
	got, err := s.member(member)
	if err != nil {
		return err
	}
	t, err := s.w.Tenant(ctx, tenant)
	if err != nil {
		return err //nolint:wrapcheck // the harness names the tenant
	}
	if got != t.Key {
		return fmt.Errorf("%w: %s is %q, want the %s key %q", harness.ErrStep, member, got, tenant, t.Key)
	}
	return nil
}

// eventuallyListed waits until module's versions, failed ones too, list
// number at the commit kept as commit with no triggeredBy, as a push
// releases one, and keeps its ID as {name}.
func (s *versionSteps) eventuallyListed(ctx context.Context, token, number, module, commit, name, replica string) error {
	target := "/api/v1/modules/" + module + "/versions?includeFailed=true"
	return deps.Eventually(ctx, "version "+number+" of "+module, func(ctx context.Context) (bool, error) {
		r, err := s.w.Do(ctx, replica, token, http.MethodGet, target, nil)
		if err != nil {
			return false, err //nolint:wrapcheck // the harness names the request
		}
		var p struct {
			Items []struct {
				ID          string  `json:"id"`
				Number      string  `json:"number"`
				TriggeredBy *string `json:"triggeredBy"`
				Commit      struct {
					Hash string `json:"hash"`
				} `json:"commit"`
			} `json:"items"`
		}
		if r.Status != http.StatusOK || json.Unmarshal(r.Body, &p) != nil {
			return false, fmt.Errorf("%w: not a page of versions: %d %s", harness.ErrStep, r.Status, r.Body)
		}
		for _, v := range p.Items {
			if v.Number != number {
				continue
			}
			if v.Commit.Hash != s.w.IDs[commit] || v.TriggeredBy != nil {
				return false, fmt.Errorf("%w: version %s is at %s by %v, want %s by nobody",
					harness.ErrStep, number, v.Commit.Hash, v.TriggeredBy, s.w.IDs[commit])
			}
			s.w.IDs[name] = v.ID
			return true, nil
		}
		return false, fmt.Errorf("%w: the versions list no %s: %s", harness.ErrStep, number, r.Body)
	})
}
