package http

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/binding"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/chat"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

// channels is an in-memory chat.Store of one account's grants, failing
// whenever st is down.
type channels struct {
	st     *store
	grants map[kernel.ULID]chat.Grant
	trail  []kernel.AuditEntry
}

func (c *channels) ChatGrants(_ context.Context, _ kernel.AccountID, system accessapi.ChatSystem, after kernel.ULID, limit int) ([]chat.Grant, error) {
	var out []chat.Grant
	for _, g := range c.grants {
		if (system == "" || g.System == system) && (after.IsZero() || g.ID.String() > after.String()) {
			out = append(out, g)
		}
	}
	slices.SortFunc(out, func(a, b chat.Grant) int { return strings.Compare(a.ID.String(), b.ID.String()) })
	return out[:min(len(out), limit)], c.st.err()
}

func (c *channels) ChatGrant(_ context.Context, acct kernel.AccountID, id kernel.ULID) (chat.Grant, error) {
	g, ok := c.grants[id]
	if err := c.st.err(); err != nil {
		return g, err
	}
	if !ok || g.Account != acct {
		return chat.Grant{}, port.ErrNotFound
	}
	return g, nil
}

func (c *channels) write(g chat.Grant, e kernel.AuditEntry) error {
	for id, other := range c.grants {
		if id != g.ID && other.System == g.System && other.Channel == g.Channel {
			return &chat.Taken{System: g.System}
		}
	}
	c.grants[g.ID], c.trail = g, append(c.trail, e)
	return c.st.err()
}

func (c *channels) CreateChatGrant(_ context.Context, g chat.Grant, e kernel.AuditEntry) error {
	return c.write(g, e)
}

func (c *channels) UpdateChatGrant(_ context.Context, g chat.Grant, expect kernel.Expect, e kernel.AuditEntry) error {
	if err := expect.Check(g.Version); err != nil {
		return err
	}
	g.Version++
	return c.write(g, e)
}

func (c *channels) DeleteChatGrant(_ context.Context, _ kernel.AccountID, id kernel.ULID, expect kernel.Expect, e kernel.AuditEntry) error {
	if err := expect.Check(c.grants[id].Version); err != nil {
		return err
	}
	delete(c.grants, id)
	c.trail = append(c.trail, e)
	return c.st.err()
}

func (c *channels) ChannelGrant(context.Context, kernel.AccountID, accessapi.ChatSystem, string) (kernel.ULID, error) {
	return kernel.ULID{}, c.st.err()
}

func (c *channels) ChatPerson(context.Context, kernel.AccountID, accessapi.ChatSystem, string) (chat.Person, bool, error) {
	return chat.Person{}, false, c.st.err()
}

func (c *channels) ChatLogin(context.Context, accessapi.ChatRequest) ([]binding.Binding, error) {
	return nil, c.st.err()
}

func TestUnitChannelGrantsAreManagedThroughTheAPI(t *testing.T) {
	const grants = "/managed-user-group-integrations"
	w := newWorld(t)
	me := "Bearer " + w.exchange(t).Jwt
	rec := w.do(
		t,
		http.MethodPost,
		grants,
		me,
		`{"integrationName":"ops","integrationType":"SLACK","slackChannelID":"C1","accessRules":[{"space":"acme","spaceAccessLevel":"READ"}]}`,
	)
	ops := decode[api.ManagedUserGroupIntegration](t, rec)
	if rec.Code != http.StatusCreated || ops.SlackChannelID == nil || *ops.SlackChannelID != "C1" || ops.TeamsChannelID != nil || len(ops.AccessRules) != 1 {
		t.Fatalf("create = %d %s", rec.Code, rec.Body)
	}
	rec = w.do(t, http.MethodPost, grants, me, `{"integrationName":"ops","integrationType":"MICROSOFT_TEAMS","teamsChannelID":"C1","accessRules":[]}`)
	if in := decode[api.ManagedUserGroupIntegration](t, rec); rec.Code != http.StatusCreated || in.TeamsChannelID == nil || in.SlackChannelID != nil {
		t.Fatalf("create for Teams = %d %s", rec.Code, rec.Body)
	}
	for query, want := range map[string]int{"": 2, "?integrationType=SLACK": 1, "?limit=1": 1} {
		if list := decode[api.ManagedUserGroupIntegrationPage](
			t,
			w.do(t, http.MethodGet, grants+query, me, ""),
		); len(list.Items) != want ||
			(list.NextCursor != nil) != (query == "?limit=1") {
			t.Errorf("list%s = %+v", query, list)
		}
	}
	one := grants + "/" + ops.Id
	wantTag(t, "read", w.do(t, http.MethodGet, one, me, ""), "1")
	put := `{"integrationName":"calls","slackChannelID":"C2","accessRules":[]}`
	wantStale(t, "a stale PUT", w.conditional(t, http.MethodPut, one, me, `"7"`, put))
	wantStale(t, "a stale PATCH", w.conditional(t, http.MethodPatch, one, me, `"7"`, `{"integrationName":"x"}`))
	wantStale(t, "a stale DELETE", w.conditional(t, http.MethodDelete, one, me, `"7"`, ""))
	wantTag(t, "a PUT naming the version", w.conditional(t, http.MethodPut, one, me, `"1"`, put), "2")
	rec = w.conditional(t, http.MethodPatch, one, me, "", `{"integrationName":"on call"}`)
	wantTag(t, "a PATCH", rec, "3")
	if got := decode[api.ManagedUserGroupIntegration](t, rec); got.IntegrationName != "on call" || *got.SlackChannelID != "C2" {
		t.Errorf("a PATCH = %+v", got)
	}

	rec = w.do(t, http.MethodPost, grants, me, `{"integrationName":"again","integrationType":"SLACK","slackChannelID":"C2","accessRules":[]}`)
	if p := decode[problem.Problem](t, rec); rec.Code != http.StatusConflict || p.Detail != "integration for this slack channel ID already exists" {
		t.Errorf("a second grant = %d %+v", rec.Code, p)
	}
	for _, c := range []struct {
		method, target, body string
		code                 int
	}{
		{http.MethodGet, grants + "/nope", "", http.StatusNotFound},
		{http.MethodPut, grants + "/nope", put, http.StatusNotFound},
		{http.MethodPatch, grants + "/nope", `{}`, http.StatusNotFound},
		{http.MethodDelete, grants + "/nope", "", http.StatusNotFound},
		{http.MethodGet, grants + "?cursor=nope", "", http.StatusBadRequest},
		{http.MethodPost, grants, `{"integrationName":"x","integrationType":"SLACK","teamsChannelID":"C9","accessRules":[]}`, http.StatusUnprocessableEntity},
		{http.MethodPost, grants, `{"integrationName":"x","integrationType":"SLACK","slackChannelID":"C9","accessRules":[{"space":"nowhere","spaceAccessLevel":"READ"}]}`, http.StatusUnprocessableEntity},
		{http.MethodPut, one, `{"integrationName":"x","slackChannelID":"C9","accessRules":[{"space":"nowhere","spaceAccessLevel":"READ"}]}`, http.StatusUnprocessableEntity},
	} {
		if rec := w.conditional(t, c.method, c.target, me, "", c.body); rec.Code != c.code {
			t.Errorf("%s %s = %d %s, want %d", c.method, c.target, rec.Code, rec.Body, c.code)
		}
	}
	if rec := w.conditional(t, http.MethodDelete, one, me, `"3"`, ""); rec.Code != http.StatusOK || len(w.chats.grants) != 1 {
		t.Errorf("a DELETE naming the version = %d %s", rec.Code, rec.Body)
	}
	if len(w.chats.trail) != 5 {
		t.Errorf("%d changes audited, want 5", len(w.chats.trail))
	}
	w.st.down = true
	if rec := w.do(t, http.MethodGet, grants, me, ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("a list with the store down = %d", rec.Code)
	}
}

func TestUnitChannelGrantsNeedAPrincipal(t *testing.T) {
	s, ctx := Server{}, t.Context()
	for name, call := range map[string]func() error{
		"list": func() error {
			_, err := s.ManagedUserGroupIntegrations(ctx, api.ManagedUserGroupIntegrationsRequestObject{})
			return err
		},
		"read": func() error {
			_, err := s.ManagedUserGroupIntegration(ctx, api.ManagedUserGroupIntegrationRequestObject{})
			return err
		},
		"create": func() error {
			_, err := s.ManagedUserGroupIntegrationCreate(ctx, api.ManagedUserGroupIntegrationCreateRequestObject{})
			return err
		},
		"update": func() error {
			_, err := s.ManagedUserGroupIntegrationUpdate(ctx, api.ManagedUserGroupIntegrationUpdateRequestObject{})
			return err
		},
		"patch": func() error {
			_, err := s.ManagedUserGroupIntegrationPatch(ctx, api.ManagedUserGroupIntegrationPatchRequestObject{})
			return err
		},
		"delete": func() error {
			_, err := s.ManagedUserGroupIntegrationDelete(ctx, api.ManagedUserGroupIntegrationDeleteRequestObject{})
			return err
		},
	} {
		if err := call(); err == nil {
			t.Errorf("%s with no principal succeeded", name)
		}
	}
}
