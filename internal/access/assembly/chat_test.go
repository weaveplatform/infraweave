package assembly

import (
	"context"
	"errors"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/account"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/binding"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/chat"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/role"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/space"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/user"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
)

// office is an account with the spaces top > dev > team, and top > isolated,
// served by two servers; the changes are made on the first and the requests
// decided on the second.
type office struct {
	t      *testing.T
	db     *sql.DB
	a, b   *Domain
	acct   account.Account
	admin  kernel.Principal
	spaces map[string]kernel.ULID
	// dev is the slug of the space dev.
	dev string
}

func newOffice(t *testing.T) *office {
	t.Helper()
	d, db, acct, dev := devSpace(t)
	o := &office{
		t: t, db: db, a: d, acct: acct, b: mustNew(t, Deps{DB: db.Primary(), Settings: DefaultSettings()}),
		admin: claimed(t, d, db, acct), spaces: map[string]kernel.ULID{"top": acct.ID.ULID, "dev": dev.ID},
	}
	o.admin.Login, o.admin.Source, o.admin.Identity = "alice", "oidc", "alice"
	o.dev = dev.Slug
	for _, sp := range []struct{ name, under string }{{"Team", dev.Slug}, {"Isolated", acct.Slug.String()}} {
		made, err := d.spaces.Create(t.Context(), admin(acct.ID), sp.under, space.Space{Name: sp.name, InheritEntities: sp.name == "Team"})
		if err != nil {
			t.Fatal(err)
		}
		o.spaces[sp.name] = made.ID
	}
	return o
}

func (o *office) request(change ...func(*accessapi.ChatRequest)) accessapi.ChatRequest {
	r := accessapi.ChatRequest{
		Account: o.acct.ID, System: accessapi.Slack, At: time.Now(), Command: "/infraweave help",
		Channel: accessapi.ChatPlace{ID: "C1"}, Team: accessapi.ChatPlace{ID: "T1"}, User: accessapi.ChatUser{ID: "U1", InTeam: true},
	}
	for _, c := range change {
		c(&r)
	}
	return r
}

// want checks which spaces r may read and write on the second server.
func (o *office) want(what string, r accessapi.ChatRequest, read, write string) accessapi.ChatAccess {
	o.t.Helper()
	access, err := o.b.ChatAuthorizer().AuthorizeChat(o.t.Context(), r)
	if err != nil {
		o.t.Fatalf("%s: %v", what, err)
	}
	may := func(action accessapi.Action) string {
		var out string
		for _, name := range []string{"top", "dev", "Team", "Isolated"} {
			if access.May(action, o.spaces[name]) {
				out += name + " "
			}
		}
		return out
	}
	if gotRead, gotWrite := may(accessapi.ActionSpaceRead), may(accessapi.ActionRunConfirm); gotRead != read || gotWrite != write {
		o.t.Errorf("%s: reads %q and writes %q, want %q and %q", what, gotRead, gotWrite, read, write)
	}
	return access
}

func (o *office) grant(system accessapi.ChatSystem, channel, level, in string) chat.Grant {
	o.t.Helper()
	input := chat.Input{Name: "ops", SlackChannel: &channel}
	if system == accessapi.MicrosoftTeams {
		input = chat.Input{Name: "ops", TeamsChannel: &channel}
	}
	g, err := o.a.chat.Create(o.t.Context(), o.admin, "192.0.2.1", system, input)
	if err != nil {
		o.t.Fatal(err)
	}
	o.allow(g, level, in)
	return g
}

func (o *office) allow(g chat.Grant, level, in string) {
	o.t.Helper()
	o.bind(binding.ActorChatChannel, g.ID, level, in)
}

func (o *office) bind(kind binding.ActorKind, id kernel.ULID, level, in string) {
	o.t.Helper()
	r, err := o.a.store.RoleID(o.t.Context(), o.acct.ID, level)
	if err != nil {
		o.t.Fatal(err)
	}
	if err := o.a.bindings.ReplaceRules(o.t.Context(), o.acct.ID, kind, id, []binding.Binding{{
		AccountID: o.acct.ID, ID: kernel.NewULID(), RoleID: r, SpaceID: o.spaces[in], Origin: binding.OriginAccessRule, CreatedBy: "test",
	}}); err != nil {
		o.t.Fatal(err)
	}
}

func (o *office) exec(query string, args ...any) {
	o.t.Helper()
	if _, err := o.db.Primary().Exec(o.t.Context(), query, args...); err != nil {
		o.t.Fatal(err)
	}
}

func inTeams(r *accessapi.ChatRequest) { r.System = accessapi.MicrosoftTeams }

func TestAccAChatRequestIsRefusedWithoutAGrant(t *testing.T) {
	o := newOffice(t)
	o.want("Slack", o.request(), "", "")
	o.want("Teams", o.request(inTeams), "", "")
	o.want("another account", o.request(func(r *accessapi.ChatRequest) { r.Account = kernel.AccountID{} }), "", "")
}

func TestAccAChannelsGrantCoversItsSpaceAndThoseBelow(t *testing.T) {
	for _, system := range []accessapi.ChatSystem{accessapi.Slack, accessapi.MicrosoftTeams} {
		t.Run(string(system), func(t *testing.T) {
			o := newOffice(t)
			here := o.request(func(r *accessapi.ChatRequest) { r.System = system })
			g := o.grant(system, "C1", role.SpaceReader, "dev")
			o.want("a read grant", here, "dev Team ", "")
			o.allow(g, role.SpaceWriter, "dev")
			o.want("a write grant", here, "dev Team ", "dev Team ")
			o.allow(g, role.SpaceWriter, "Team")
			o.want("a grant on an inheriting space", here, "Team ", "Team ")
			o.want("another channel", o.request(func(r *accessapi.ChatRequest) { r.System, r.Channel.ID = system, "C2" }), "", "")
			other := map[accessapi.ChatSystem]accessapi.ChatSystem{accessapi.Slack: accessapi.MicrosoftTeams, accessapi.MicrosoftTeams: accessapi.Slack}[system]
			o.want("the other system", o.request(func(r *accessapi.ChatRequest) { r.System = other }), "", "")
		})
	}
}

func TestAccAChannelsGrantIsNotForOutsiders(t *testing.T) {
	for _, system := range []accessapi.ChatSystem{accessapi.Slack, accessapi.MicrosoftTeams} {
		t.Run(string(system), func(t *testing.T) {
			o := newOffice(t)
			o.grant(system, "C1", role.SpaceAdmin, "top")
			outsider := o.request(func(r *accessapi.ChatRequest) { r.System, r.User.InTeam = system, false })
			o.want("an outsider", outsider, "", "")
			ids := user.ChatIDs{SlackMemberID: "U1"}
			if system == accessapi.MicrosoftTeams {
				ids = user.ChatIDs{TeamsUserID: "U1"}
			}
			bob := kernel.NewMemberID()
			o.exec(`INSERT INTO members (organization_id, id, login, name, email, status) VALUES ($1, $2, 'bob', 'Bob', '', 'active')`, o.acct.OrganizationID, bob)
			o.exec(`INSERT INTO account_users (account_id, organization_id, member_id) VALUES ($1, $2, $3)`, o.acct.ID, o.acct.OrganizationID, bob)
			o.bind(binding.ActorUser, bob.ULID, role.SpaceWriter, "Isolated")
			if _, err := o.a.users.Update(t.Context(), o.admin, "", bob.String(), kernel.Expect{}, ids); err != nil {
				t.Fatal(err)
			}
			if got := o.want("an outsider who is a managed user", outsider, "Isolated ", "Isolated "); got.Member != bob {
				t.Errorf("acts as %s", got.Member)
			}
		})
	}
}

func TestAccAChangedGrantHoldsAtTheNextRequest(t *testing.T) {
	o := newOffice(t)
	g := o.grant(accessapi.Slack, "C1", role.SpaceWriter, "dev")
	o.want("before", o.request(), "dev Team ", "dev Team ")
	o.allow(g, role.SpaceReader, "Isolated")
	o.want("narrowed", o.request(), "Isolated ", "")
	moved := "C2"
	if _, err := o.a.chat.Update(t.Context(), o.admin, "", g.ID.String(), kernel.Expect{}, chat.Input{Name: "ops", SlackChannel: &moved}); err != nil {
		t.Fatal(err)
	}
	o.want("moved away", o.request(), "", "")
	there := o.request(func(r *accessapi.ChatRequest) { r.Channel.ID = moved })
	o.want("moved to", there, "Isolated ", "")
	if _, err := o.a.chat.Delete(t.Context(), o.admin, "", g.ID.String(), kernel.Expect{}); err != nil {
		t.Fatal(err)
	}
	o.want("deleted", there, "", "")
	o.grant(accessapi.Slack, moved, role.SpaceReader, "dev")
	o.want("a new grant has nothing of the old", there, "dev Team ", "")
}

func TestAccAChannelsGrantStaysInItsAccount(t *testing.T) {
	o := newOffice(t)
	o.grant(accessapi.Slack, "C1", role.SpaceAdmin, "top")
	o.want("here", o.request(), "top dev Team Isolated ", "top dev Team Isolated ")
	other, err := account.New(o.acct.OrganizationID, "secondAccount.", "second", "Second")
	if err != nil {
		t.Fatal(err)
	}
	o.exec(`INSERT INTO accounts (organization_id, id, slug, name) VALUES ($1, $2, 'second', 'Second')`, other.OrganizationID, other.ID)
	o.want("the same workspace's channel in another account", o.request(func(r *accessapi.ChatRequest) { r.Account = other.ID }), "", "")
}

func TestAccAManagedUserHasTheirOwnPermissionsInAnyChannel(t *testing.T) {
	for system, ids := range map[accessapi.ChatSystem]user.ChatIDs{accessapi.Slack: {SlackMemberID: "U1"}, accessapi.MicrosoftTeams: {TeamsUserID: "u1"}} {
		t.Run(string(system), func(t *testing.T) {
			o := newOffice(t)
			here := o.request(func(r *accessapi.ChatRequest) { r.System = system })
			bob := kernel.NewMemberID()
			o.exec(`INSERT INTO members (organization_id, id, login, name, email, status) VALUES ($1, $2, 'bob', 'Bob', '', 'active')`, o.acct.OrganizationID, bob)
			o.exec(`INSERT INTO account_users (account_id, organization_id, member_id) VALUES ($1, $2, $3)`, o.acct.ID, o.acct.OrganizationID, bob)
			o.bind(binding.ActorUser, bob.ULID, role.SpaceWriter, "Isolated")
			o.want("no chat ID", here, "", "")
			set := func(id kernel.MemberID, ids user.ChatIDs) {
				t.Helper()
				if _, err := o.a.users.Update(t.Context(), o.admin, "", id.String(), kernel.Expect{}, ids); err != nil {
					t.Fatal(err)
				}
			}
			set(bob, ids)
			if got := o.want("their chat ID", here, "Isolated ", "Isolated "); got.Member != bob || got.Login != "bob" {
				t.Errorf("acts as %s %q", got.Member, got.Login)
			}
			o.grant(system, "C1", role.SpaceReader, "dev")
			o.want("with the channel's grant", here, "dev Team Isolated ", "Isolated ")

			set(o.admin.MemberID, ids)
			if got := o.want("an ID of two managed users", here, "dev Team ", ""); !got.Member.IsZero() {
				t.Errorf("acts as %s", got.Member)
			}
			set(o.admin.MemberID, user.ChatIDs{})
			o.exec(`UPDATE members SET status = 'deactivated' WHERE id = $1`, bob)
			o.want("blocked", here, "dev Team ", "")
			o.exec(`UPDATE members SET status = 'active' WHERE id = $1`, bob)
			o.want("unblocked", here, "dev Team Isolated ", "Isolated ")
			if _, err := o.a.users.Delete(t.Context(), o.admin, "", bob.String(), kernel.Expect{}); err != nil {
				t.Fatal(err)
			}
			o.want("removed", here, "dev Team ", "")
		})
	}
}

type loginPolicies func(accessapi.LoginRequest) (accessapi.LoginEvaluation, error)

func (f loginPolicies) EvaluateLogin(_ context.Context, r accessapi.LoginRequest) (accessapi.LoginEvaluation, error) {
	return f(r)
}

func TestAccUnderLoginPoliciesThePolicyDecides(t *testing.T) {
	o := newOffice(t)
	o.grant(accessapi.Slack, "C1", role.SpaceAdmin, "top")
	if _, err := o.a.users.Update(t.Context(), o.admin, "", o.admin.MemberID.String(), kernel.Expect{}, user.ChatIDs{SlackMemberID: "U1"}); err != nil {
		t.Fatal(err)
	}
	o.exec(`UPDATE accounts SET authorization_scheme = 'LOGIN_POLICIES', authz_version = authz_version + 1 WHERE id = $1`, o.acct.ID)
	o.want("no evaluator", o.request(), "", "")
	for what, c := range map[string]struct {
		answer      accessapi.LoginEvaluation
		read, write string
	}{
		"no policy":         {},
		"no answer":         {answer: accessapi.LoginEvaluation{HasPolicies: true, SpaceWrite: []string{o.dev}}},
		"no space":          {answer: accessapi.LoginEvaluation{HasPolicies: true, Allow: true}},
		"a space to read":   {answer: accessapi.LoginEvaluation{HasPolicies: true, Allow: true, SpaceRead: []string{o.dev}}, read: "dev Team "},
		"a space to write":  {answer: accessapi.LoginEvaluation{HasPolicies: true, Allow: true, SpaceWrite: []string{o.dev}}, read: "dev Team ", write: "dev Team "},
		"a role in a space": {answer: accessapi.LoginEvaluation{HasPolicies: true, Allow: true, Roles: map[string][]string{o.dev: {"space-reader"}}}, read: "dev Team "},
		"an unknown space":  {answer: accessapi.LoginEvaluation{HasPolicies: true, Allow: true, SpaceRead: []string{o.dev, "nowhere"}}},
	} {
		o.b.BindLoginEvaluator(loginPolicies(func(r accessapi.LoginRequest) (accessapi.LoginEvaluation, error) {
			if r.Chat == nil || r.Chat.User.ID != "U1" || len(r.Spaces) != 5 {
				t.Errorf("%s: evaluated %+v", what, r)
			}
			return c.answer, nil
		}))
		if got := o.want(what, o.request(), c.read, c.write); got.Member != o.admin.MemberID {
			t.Errorf("%s: the managed user is %s", what, got.Member)
		}
	}
	o.b.BindLoginEvaluator(loginPolicies(func(accessapi.LoginRequest) (accessapi.LoginEvaluation, error) {
		return accessapi.LoginEvaluation{HasPolicies: true, Allow: true, SpaceRead: []string{o.dev}}, nil
	}))
	o.want("an outsider the policy allows", o.request(func(r *accessapi.ChatRequest) { r.User.InTeam = false }), "dev Team ", "")
	failed := errors.New("the policies failed")
	o.b.BindLoginEvaluator(loginPolicies(func(accessapi.LoginRequest) (accessapi.LoginEvaluation, error) {
		return accessapi.LoginEvaluation{HasPolicies: true, Allow: true, Admin: true}, failed
	}))
	access, err := o.b.ChatAuthorizer().AuthorizeChat(t.Context(), o.request())
	if !errors.Is(err, failed) || access.May(accessapi.ActionSpaceRead, o.spaces["top"]) {
		t.Errorf("a failing policy: %+v, %v", access, err)
	}
}
