package chat_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/authz"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/binding"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/chat"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

var errDown = errors.New("the store is down")

// store holds one grant and fails the read that fail names.
type store struct {
	grant chat.Grant
	trail []kernel.AuditEntry
	fail  string
}

func (s *store) at(read string) error {
	if s.fail == read {
		return errDown
	}
	return nil
}

func (s *store) ChatGrants(context.Context, kernel.AccountID, accessapi.ChatSystem, kernel.ULID, int) ([]chat.Grant, error) {
	return []chat.Grant{s.grant}, nil
}

func (s *store) ChatGrant(_ context.Context, acct kernel.AccountID, id kernel.ULID) (chat.Grant, error) {
	if s.grant.Account != acct || s.grant.ID != id {
		return chat.Grant{}, port.ErrNotFound
	}
	return s.grant, nil
}

func (s *store) CreateChatGrant(_ context.Context, g chat.Grant, e kernel.AuditEntry) error {
	s.grant, s.trail = g, append(s.trail, e)
	return nil
}

func (s *store) UpdateChatGrant(_ context.Context, g chat.Grant, _ kernel.Expect, e kernel.AuditEntry) error {
	s.grant, s.trail = g, append(s.trail, e)
	return s.at("update")
}

func (s *store) DeleteChatGrant(_ context.Context, _ kernel.AccountID, _ kernel.ULID, _ kernel.Expect, e kernel.AuditEntry) error {
	s.grant, s.trail = chat.Grant{}, append(s.trail, e)
	return nil
}

func (s *store) ChannelGrant(context.Context, kernel.AccountID, accessapi.ChatSystem, string) (kernel.ULID, error) {
	return s.grant.ID, s.at("grant")
}

func (s *store) ChatPerson(context.Context, kernel.AccountID, accessapi.ChatSystem, string) (chat.Person, bool, error) {
	return chat.Person{}, false, s.at("person")
}

func (s *store) ChatLogin(context.Context, accessapi.ChatRequest) ([]binding.Binding, error) {
	return nil, s.at("login")
}

func (s *store) Current(context.Context, kernel.AccountID) (*authz.Snapshot, error) {
	return &authz.Snapshot{}, s.at("snapshot")
}

func TestUnitAGrantNamesTheOneChannelOfItsSystem(t *testing.T) {
	st := &store{}
	svc := chat.NewService(chat.Deps{Store: st, Snapshots: st, Now: time.Now})
	p := kernel.Principal{AccountID: kernel.NewAccountID(), Login: "grace", Source: "oidc", Identity: "grace"}
	c1 := "C1"
	for what, c := range map[string]struct {
		system accessapi.ChatSystem
		in     chat.Input
		want   []string
	}{
		"Slack":                {accessapi.Slack, chat.Input{Name: "ops", SlackChannel: &c1}, nil},
		"Teams":                {accessapi.MicrosoftTeams, chat.Input{Name: "ops", TeamsChannel: &c1}, nil},
		"no name":              {accessapi.Slack, chat.Input{SlackChannel: &c1}, []string{"/integrationName"}},
		"no channel":           {accessapi.Slack, chat.Input{Name: "ops"}, []string{"/slackChannelID"}},
		"an empty channel":     {accessapi.MicrosoftTeams, chat.Input{Name: "ops", TeamsChannel: new("")}, []string{"/teamsChannelID"}},
		"the other's channel":  {accessapi.MicrosoftTeams, chat.Input{Name: "ops", SlackChannel: &c1}, []string{"/teamsChannelID", "/slackChannelID"}},
		"the channels of both": {accessapi.Slack, chat.Input{Name: "ops", SlackChannel: &c1, TeamsChannel: &c1}, []string{"/teamsChannelID"}},
	} {
		g, err := svc.Create(t.Context(), p, "192.0.2.1", c.system, c.in)
		var got []string
		if invalid, ok := errors.AsType[*kernel.Invalid](err); ok {
			for _, f := range invalid.Errors {
				got = append(got, f.Pointer)
			}
		}
		if !slices.Equal(got, c.want) || (c.want == nil) != (err == nil) || c.want == nil && g.Channel != c1 {
			t.Errorf("%s: %+v, %v", what, g, err)
		}
	}
	if _, err := svc.Create(t.Context(), p, "", "IRC", chat.Input{Name: "ops"}); err == nil {
		t.Error("a grant of an unknown system was created")
	}
}

func TestUnitAGrantsChangesAreAudited(t *testing.T) {
	st := &store{}
	svc := chat.NewService(chat.Deps{Store: st, Snapshots: st, Now: time.Now})
	p := kernel.Principal{AccountID: kernel.NewAccountID(), Login: "grace", Source: "oidc", Identity: "grace"}
	c1, c2 := "C1", "C2"
	g, err := svc.Create(t.Context(), p, "192.0.2.1", accessapi.Slack, chat.Input{Name: "ops", SlackChannel: &c1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Update(t.Context(), p, "192.0.2.1", g.ID.String(), kernel.Expect{}, chat.Input{Name: "ops", TeamsChannel: &c2}); err == nil {
		t.Error("a grant changed its system")
	}
	if g, err = svc.Update(t.Context(), p, "192.0.2.1", g.ID.String(), kernel.Expect{}, chat.Input{Name: "ops", SlackChannel: &c2}); err != nil || g.Channel != c2 {
		t.Errorf("update = %+v, %v", g, err)
	}
	st.fail = "update"
	if _, err := svc.Update(t.Context(), p, "", g.ID.String(), kernel.Expect{}, chat.Input{Name: "ops", SlackChannel: &c2}); !errors.Is(err, errDown) {
		t.Errorf("a failed update = %v", err)
	}
	st.trail = st.trail[:2]
	if _, err := svc.Delete(t.Context(), p, "192.0.2.1", g.ID.String(), kernel.Expect{}); err != nil {
		t.Error(err)
	}
	for i, want := range []struct{ action, channel string }{{chat.ActionCreate, c1}, {chat.ActionUpdate, c2}, {chat.ActionDelete, c2}} {
		e := st.trail[i]
		var body map[string]string
		if err := json.Unmarshal(e.Body, &body); err != nil {
			t.Fatal(err)
		}
		if e.Action != want.action || e.Actor.Username != "oidc::grace" || e.AffectedResource.ID != g.ID.String() || body["slackChannelID"] != want.channel ||
			e.RemoteIP != "192.0.2.1" {
			t.Errorf("change %d is audited as %+v %v", i, e, body)
		}
	}
	other := kernel.Principal{AccountID: kernel.NewAccountID(), Source: "api", Identity: "admin"}
	if _, err := svc.Update(t.Context(), other, "", g.ID.String(), kernel.Expect{}, chat.Input{}); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("another account's update = %v", err)
	}
	if _, err := svc.Delete(t.Context(), other, "", "nope", kernel.Expect{}); !errors.Is(err, port.ErrNotFound) {
		t.Errorf("another account's deletion = %v", err)
	}
}

func TestUnitARequestAFailedReadOrAMissingIDAllowsNothing(t *testing.T) {
	whole := accessapi.ChatRequest{
		Account: kernel.NewAccountID(),
		System:  accessapi.Slack,
		Channel: accessapi.ChatPlace{ID: "C1"},
		User:    accessapi.ChatUser{ID: "U1", InTeam: true},
	}
	for _, read := range []string{"snapshot", "person", "grant"} {
		st := &store{fail: read}
		access, err := chat.NewService(chat.Deps{Store: st, Snapshots: st}).AuthorizeChat(t.Context(), whole)
		if !errors.Is(err, errDown) || access.May(accessapi.ActionSpaceRead, whole.Account.ULID) {
			t.Errorf("%s fails: %+v, %v", read, access, err)
		}
	}
	for what, change := range map[string]func(*accessapi.ChatRequest){
		"no account":     func(r *accessapi.ChatRequest) { r.Account = kernel.AccountID{} },
		"unknown system": func(r *accessapi.ChatRequest) { r.System = "IRC" },
		"no channel":     func(r *accessapi.ChatRequest) { r.Channel.ID = "" },
		"no user":        func(r *accessapi.ChatRequest) { r.User.ID = "" },
	} {
		r := whole
		change(&r)
		// Any read would fail, so an answer without an error read nothing.
		st := &store{fail: "snapshot"}
		access, err := chat.NewService(chat.Deps{Store: st, Snapshots: st}).AuthorizeChat(t.Context(), r)
		if err != nil || access.May(accessapi.ActionSpaceRead, whole.Account.ULID) {
			t.Errorf("%s: %+v, %v", what, access, err)
		}
	}
}

func TestUnitAGrantIsReadInItsAccount(t *testing.T) {
	g := chat.Grant{Account: kernel.NewAccountID(), ID: kernel.NewULID(), System: accessapi.Slack, Channel: "C1"}
	svc := chat.NewService(chat.Deps{Store: &store{grant: g}})
	p := kernel.Principal{AccountID: g.Account, Source: "api", Identity: "admin"}
	if all, err := svc.Grants(t.Context(), p, accessapi.Slack, kernel.ULID{}, 10); err != nil || !slices.Equal(all, []chat.Grant{g}) {
		t.Errorf("grants = %+v, %v", all, err)
	}
	if one, err := svc.Grant(t.Context(), p, g.ID.String()); err != nil || one != g {
		t.Errorf("grant = %+v, %v", one, err)
	}
}
