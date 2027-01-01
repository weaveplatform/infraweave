package connecting_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/test/lab/chatlive"
)

var errDown = errors.New("the database is down")

// memory is a Store of one process. down names the method that fails.
type memory struct {
	down       string
	ids        map[kernel.AccountID]kernel.ULID
	apps       map[kernel.AccountID]connecting.Credentials
	states     []connecting.State
	workspaces []connecting.Connected
	audits     []kernel.AuditEntry
}

func newMemory() *memory {
	return &memory{ids: map[kernel.AccountID]kernel.ULID{}, apps: map[kernel.AccountID]connecting.Credentials{}}
}

func (m *memory) fails(method string) error {
	if m.down == method {
		return errDown
	}
	return nil
}

func (m *memory) AppID(_ context.Context, account kernel.AccountID, fresh kernel.ULID) (kernel.ULID, error) {
	if _, ok := m.ids[account]; !ok {
		m.ids[account] = fresh
	}
	return m.ids[account], m.fails("AppID")
}

func (m *memory) OwnApp(_ context.Context, account kernel.AccountID) (connecting.App, bool, error) {
	c, ok := m.apps[account]
	return connecting.App{ID: m.ids[account].String(), Account: account, Credentials: c}, ok, m.fails("OwnApp")
}

func (m *memory) AppByID(ctx context.Context, id kernel.ULID) (connecting.App, bool, error) {
	for account, known := range m.ids {
		if known == id {
			return m.OwnApp(ctx, account)
		}
	}
	return connecting.App{}, false, m.fails("AppByID")
}

func (m *memory) SetApp(_ context.Context, account kernel.AccountID, c connecting.Credentials) error {
	m.apps[account] = c
	return m.fails("SetApp")
}

func (m *memory) ClearApp(_ context.Context, account kernel.AccountID) error {
	delete(m.apps, account)
	return m.fails("ClearApp")
}

func (m *memory) SaveState(_ context.Context, s connecting.State) error {
	m.states = append(m.states, s)
	return m.fails("SaveState")
}

func (m *memory) TakeState(_ context.Context, hash []byte, account kernel.AccountID, actor kernel.ULID, now time.Time) (connecting.State, bool, error) {
	i := slices.IndexFunc(m.states, func(s connecting.State) bool {
		return string(s.Hash) == string(hash) && s.Account == account && s.Actor == actor && now.Before(s.Expires)
	})
	if i < 0 {
		return connecting.State{}, false, m.fails("TakeState")
	}
	s := m.states[i]
	m.states = slices.Delete(m.states, i, i+1)
	return s, true, nil
}

func (m *memory) PruneStates(context.Context, time.Time) error { return m.fails("PruneStates") }

func (m *memory) Connect(_ context.Context, w connecting.Workspace, token crypt.Value) error {
	for _, c := range m.workspaces {
		if c.App == w.App && c.TeamID == w.TeamID && c.Account != w.Account {
			return connecting.ErrTaken
		}
	}
	m.workspaces = slices.DeleteFunc(m.workspaces, func(c connecting.Connected) bool { return c.Account == w.Account })
	m.workspaces = append(m.workspaces, connecting.Connected{Workspace: w, Token: token})
	return m.fails("Connect")
}

func (m *memory) Connection(_ context.Context, account kernel.AccountID) (connecting.Connected, error) {
	if err := m.fails("Connection"); err != nil {
		return connecting.Connected{}, err
	}
	for _, c := range m.workspaces {
		if c.Account == account {
			return c, nil
		}
	}
	return connecting.Connected{}, connecting.ErrNotConnected
}

func (m *memory) Disconnect(_ context.Context, app, team string, at time.Time) error {
	m.workspaces = slices.DeleteFunc(m.workspaces, func(c connecting.Connected) bool {
		return c.App == app && c.TeamID == team && !at.Before(c.ConnectedAt)
	})
	return m.fails("Disconnect")
}

func (m *memory) DisconnectOwn(_ context.Context, account kernel.AccountID, app string) error {
	m.workspaces = slices.DeleteFunc(m.workspaces, func(c connecting.Connected) bool { return c.Account == account && c.App == app })
	return m.fails("DisconnectOwn")
}

func (m *memory) Audit(_ context.Context, e kernel.AuditEntry) error {
	m.audits = append(m.audits, e)
	return m.fails("Audit")
}

// workspaces answers every exchange with the team the code names.
type workspaces struct{}

func (workspaces) AuthorizeURL(e connecting.Environment, client string, scopes []string, redirect, state string) string {
	return strings.Join([]string{string(e), client, strings.Join(scopes, ","), redirect, state}, " ")
}

func (workspaces) Exchange(_ context.Context, _ connecting.Environment, _ connecting.Credentials, code, _ string) (connecting.Installed, error) {
	if code == "refused" {
		return connecting.Installed{}, errDown
	}
	team := strings.TrimPrefix(code, "code-")
	return connecting.Installed{TeamID: team, TeamName: "Team " + team, Token: crypt.NewValue([]byte("token-of-" + team))}, nil
}

func credentials(name string) *connecting.Credentials {
	return &connecting.Credentials{
		ClientID: name, ClientSecret: crypt.NewValue([]byte(name + "-client-secret")), SigningSecret: crypt.NewValue([]byte(name + "-signing-secret")),
	}
}

type world struct {
	store *memory
	now   time.Time
	svc   *connecting.Service
}

func open(in connecting.Installation) *world {
	w := &world{store: newMemory(), now: time.Unix(1_800_000_000, 0)}
	w.svc = connecting.New(connecting.Deps{
		Store: w.store, Slack: workspaces{}, Installation: in, Public: "https://iw.example.com/",
		Atomic: func(ctx context.Context, run func(context.Context) error) error { return run(ctx) },
		Now:    func() time.Time { return w.now },
	})
	return w
}

func admin() kernel.Principal {
	return kernel.Principal{AccountID: kernel.AccountID{ULID: kernel.NewULID()}, ActorID: kernel.NewULID(), Login: "ada", Source: "oidc", Identity: "ada"}
}

func own(name string) connecting.Input {
	return connecting.Input{ClientID: name, ClientSecret: name + "-client-secret", SigningSecret: name + "-signing-secret"}
}

// start answers the state of a new attempt of p's.
func (w *world) start(t *testing.T, p kernel.Principal, e connecting.Environment) string {
	t.Helper()
	to, err := w.svc.Redirect(t.Context(), p, e)
	if err != nil {
		t.Fatal(err)
	}
	return to[strings.LastIndex(to, " ")+1:]
}

func (w *world) connect(t *testing.T, p kernel.Principal, team string) error {
	t.Helper()
	_, err := w.svc.Connect(t.Context(), p, connecting.Callback{State: w.start(t, p, connecting.Commercial), Code: "code-" + team})
	return err
}

func (w *world) set(t *testing.T, p kernel.Principal, name string) {
	t.Helper()
	if _, err := w.svc.SetApp(t.Context(), p, own(name)); err != nil {
		t.Fatal(err)
	}
}

func TestUnitAnAccountsOwnAppWinsOverTheInstallations(t *testing.T) {
	w := open(connecting.Installation{Commercial: credentials("shared"), Gov: credentials("shared-gov")})
	p := admin()
	for e, want := range map[connecting.Environment]string{connecting.Commercial: "COMMERCIAL shared ", connecting.GovSlack: "GOVSLACK shared-gov "} {
		if to, err := w.svc.Redirect(t.Context(), p, e); err != nil || !strings.HasPrefix(to, want) {
			t.Errorf("%s is connected at %q, %v", e, to, err)
		}
	}
	if got, err := w.svc.Config(t.Context(), p.AccountID); err != nil || got != (connecting.Config{ClientID: "shared", Gov: true}) {
		t.Errorf("the installation's app reads %+v, %v", got, err)
	}
	if got, err := w.svc.SetApp(t.Context(), p, own("mine")); err != nil || got != (connecting.Config{ClientID: "mine", CanUpdate: true, CanDelete: true, Gov: true}) {
		t.Errorf("the account's app reads %+v, %v", got, err)
	}
	for _, e := range []connecting.Environment{connecting.Commercial, connecting.GovSlack} {
		if to, err := w.svc.Redirect(t.Context(), p, e); err != nil || !strings.Contains(to, " mine ") {
			t.Errorf("%s is connected at %q, %v", e, to, err)
		}
	}
	if to, err := w.svc.Redirect(t.Context(), admin(), connecting.Commercial); err != nil || !strings.Contains(to, " shared ") {
		t.Errorf("another account is sent to %q, %v", to, err)
	}
	if got, err := w.svc.DeleteApp(t.Context(), p); err != nil || got.ClientID != "shared" {
		t.Errorf("without its app the account uses %+v, %v", got, err)
	}
	if _, err := w.svc.DeleteApp(t.Context(), p); !errors.Is(err, connecting.ErrNoApp) {
		t.Errorf("deleting the app twice: %v", err)
	}
}

func TestUnitConnectingWithoutAnAppSaysSo(t *testing.T) {
	w := open(connecting.Installation{Commercial: credentials("shared")})
	if _, err := w.svc.Redirect(t.Context(), admin(), connecting.GovSlack); !errors.Is(err, connecting.ErrNoApp) {
		t.Errorf("GovSlack without an app for it: %v", err)
	}
	if w.svc.Gov() {
		t.Error("the installation claims a GovSlack app")
	}
	w = open(connecting.Installation{})
	if _, err := w.svc.Redirect(t.Context(), admin(), connecting.Commercial); !errors.Is(err, connecting.ErrNoApp) {
		t.Errorf("no app at all: %v", err)
	}
	if got, err := w.svc.Config(t.Context(), admin().AccountID); err != nil || got != (connecting.Config{CanUpdate: true}) {
		t.Errorf("no app reads %+v, %v", got, err)
	}
}

func TestUnitTheManifestNamesThisServerAndTheAccount(t *testing.T) {
	w := open(connecting.Installation{})
	p := admin()
	text, err := w.svc.Manifest(t.Context(), p.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	var got any
	if err := json.Unmarshal([]byte(text), &got); err != nil {
		t.Fatal(err)
	}
	id := w.store.ids[p.AccountID].String()
	address := fmt.Sprintf("%q", "https://iw.example.com/webhooks/slack/"+id)
	for path, want := range map[string]string{
		"features.bot_user.display_name":           `"infraweave"`,
		"features.slash_commands.0.command":        `"/infraweave"`,
		"features.slash_commands.0.usage_hint":     `"subscribe, unsubscribe, trigger or help"`,
		"features.slash_commands.0.url":            address,
		"settings.interactivity.request_url":       address,
		"settings.interactivity.is_enabled":        `true`,
		"settings.event_subscriptions.request_url": address,
		"settings.event_subscriptions.bot_events":  `["app_uninstalled","tokens_revoked"]`,
		"oauth_config.redirect_urls":               `["https://iw.example.com/slack_oauth"]`,
		"oauth_config.scopes.bot":                  `["channels:read","chat:write","chat:write.public","commands","links:write","team:read","users:read"]`,
	} {
		if value := at(got, path); value != want {
			t.Errorf("%s is %s, want %s", path, value, want)
		}
	}
	if _, ok, err := w.svc.Inbound(t.Context(), id); err != nil || ok {
		t.Errorf("an app without credentials is found: %v, %v", ok, err)
	}
	w.set(t, p, "mine")
	if app, ok, err := w.svc.Inbound(t.Context(), id); err != nil || !ok || app.ClientID != "mine" || app.Account != p.AccountID || !app.Own() {
		t.Errorf("the app is found as %+v, %v, %v", app, ok, err)
	}
	if again, err := w.svc.Manifest(t.Context(), p.AccountID); err != nil || again != text {
		t.Errorf("the manifest changed to %s, %v", again, err)
	}
}

func at(value any, path string) string {
	for part := range strings.SplitSeq(path, ".") {
		switch v := value.(type) {
		case map[string]any:
			value = v[part]
		case []any:
			value = v[0]
		}
	}
	raw, _ := json.Marshal(value)
	return string(raw)
}

func TestUnitAWorkspaceIsConnectedByTheOneWhoStarted(t *testing.T) {
	w := open(connecting.Installation{Commercial: credentials("shared")})
	p := admin()
	state := w.start(t, p, connecting.Commercial)
	colleague, elsewhere := p, p
	colleague.ActorID = kernel.NewULID()
	elsewhere.AccountID = kernel.AccountID{ULID: kernel.NewULID()}
	for name, tc := range map[string]struct {
		by    kernel.Principal
		state string
	}{
		"another member's":        {colleague, state},
		"in another account":      {elsewhere, state},
		"a state nobody was sent": {p, "made up"},
	} {
		if _, err := w.svc.Connect(t.Context(), tc.by, connecting.Callback{State: tc.state, Code: "code-T1"}); !errors.Is(err, connecting.ErrState) {
			t.Errorf("%s: %v", name, err)
		}
	}
	got, err := w.svc.Connect(t.Context(), p, connecting.Callback{State: state, Code: "code-T1"})
	want := connecting.Workspace{Account: p.AccountID, App: "default", Environment: connecting.Commercial, TeamID: "T1", TeamName: "Team T1", ConnectedAt: w.now}
	if err != nil || got != want {
		t.Fatalf("Connect = %+v, %v", got, err)
	}
	if read, err := w.svc.Workspace(t.Context(), p.AccountID); err != nil || read != want {
		t.Errorf("Workspace = %+v, %v", read, err)
	}
	if n, err := w.svc.Count(t.Context(), p.AccountID); n != 1 || err != nil {
		t.Errorf("Count = %d, %v", n, err)
	}
	if _, err := w.svc.Connect(t.Context(), p, connecting.Callback{State: state, Code: "code-T2"}); !errors.Is(err, connecting.ErrState) {
		t.Errorf("a state used twice: %v", err)
	}
	late := w.start(t, p, connecting.Commercial)
	w.now = w.now.Add(10 * time.Minute)
	if _, err := w.svc.Connect(t.Context(), p, connecting.Callback{State: late, Code: "code-T2"}); !errors.Is(err, connecting.ErrState) {
		t.Errorf("an expired state: %v", err)
	}
}

func TestUnitAWorkspaceThatIsNotConnected(t *testing.T) {
	w := open(connecting.Installation{Commercial: credentials("shared")})
	p := admin()
	_, err := w.svc.Connect(t.Context(), p, connecting.Callback{State: w.start(t, p, connecting.Commercial), Error: "access_denied"})
	if !errors.Is(err, connecting.ErrDeclined) || !strings.Contains(err.Error(), "access_denied") {
		t.Errorf("an admin who declines: %v", err)
	}
	if _, err = w.svc.Connect(t.Context(), p, connecting.Callback{State: w.start(t, p, connecting.Commercial), Code: "refused"}); !errors.Is(err, errDown) {
		t.Errorf("a code Slack refuses: %v", err)
	}
	if err := w.connect(t, p, ""); !errors.Is(err, connecting.ErrNoTeam) {
		t.Errorf("an organization's installation: %v", err)
	}
	w.set(t, p, "mine")
	state := w.start(t, p, connecting.Commercial)
	if _, err := w.svc.DeleteApp(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Connect(t.Context(), p, connecting.Callback{State: state, Code: "code-T1"}); !errors.Is(err, connecting.ErrNoApp) {
		t.Errorf("an app that was deleted meanwhile: %v", err)
	}
	if n, err := w.svc.Count(t.Context(), p.AccountID); n != 0 || err != nil {
		t.Errorf("Count = %d, %v", n, err)
	}
}

func TestUnitTheInstallationsAppGivesAWorkspaceToOneAccount(t *testing.T) {
	w := open(connecting.Installation{Commercial: credentials("shared")})
	first, second := admin(), admin()
	if err := w.connect(t, first, "T1"); err != nil {
		t.Fatal(err)
	}
	if err := w.connect(t, second, "T1"); !errors.Is(err, connecting.ErrTaken) {
		t.Fatalf("a second account connects the workspace: %v", err)
	}
	w.set(t, second, "second")
	if err := w.connect(t, second, "T1"); err != nil {
		t.Fatalf("with an app of its own: %v", err)
	}
	if err := w.svc.Removed(t.Context(), "default", "T1", w.now); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Workspace(t.Context(), first.AccountID); !errors.Is(err, connecting.ErrNotConnected) {
		t.Errorf("the first account after its app was removed: %v", err)
	}
	if got, err := w.svc.Workspace(t.Context(), second.AccountID); err != nil || got.TeamID != "T1" {
		t.Errorf("the second account's workspace went with the first's: %+v, %v", got, err)
	}
}

func TestUnitARemovalFromBeforeTheConnectionChangesNothing(t *testing.T) {
	w := open(connecting.Installation{Commercial: credentials("shared")})
	p := admin()
	if err := w.connect(t, p, "T1"); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.Removed(t.Context(), "default", "T1", w.now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Workspace(t.Context(), p.AccountID); err != nil {
		t.Errorf("a repeated removal ended the new connection: %v", err)
	}
}

func TestUnitAnotherAppEndsTheConnectionOfTheOldOne(t *testing.T) {
	w := open(connecting.Installation{})
	p := admin()
	w.set(t, p, "mine")
	if err := w.connect(t, p, "T1"); err != nil {
		t.Fatal(err)
	}
	rotated := own("mine")
	rotated.ClientSecret = "a-new-client-secret"
	if _, err := w.svc.SetApp(t.Context(), p, rotated); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.Workspace(t.Context(), p.AccountID); err != nil {
		t.Errorf("new secrets of the same app end the connection: %v", err)
	}
	w.set(t, p, "other")
	if _, err := w.svc.Workspace(t.Context(), p.AccountID); !errors.Is(err, connecting.ErrNotConnected) {
		t.Errorf("another app keeps the old one's connection: %v", err)
	}
}

func TestUnitAnAppNeedsEveryCredential(t *testing.T) {
	w := open(connecting.Installation{})
	_, err := w.svc.SetApp(t.Context(), admin(), connecting.Input{ClientID: " "})
	invalid, ok := errors.AsType[*kernel.Invalid](err)
	if !ok || len(invalid.Errors) != 3 || invalid.Errors[0].Pointer != "/clientId" || invalid.Errors[2].Message != "signingSecret must not be empty" {
		t.Errorf("an empty app: %+v, %v", invalid, err)
	}
}

func TestUnitNoSecretIsAudited(t *testing.T) {
	w := open(connecting.Installation{})
	p := admin()
	w.set(t, p, "mine")
	if err := w.connect(t, p, "T1"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.DeleteApp(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	actions := make([]string, 0, len(w.store.audits))
	for _, e := range w.store.audits {
		actions = append(actions, e.Action)
		if raw := fmt.Sprintf("%+v %s", e, e.AffectedResource.Metadata); strings.Contains(raw, "secret") || strings.Contains(raw, "token-of") || e.Actor.Username != "oidc::ada" {
			t.Errorf("the entry holds %s", raw)
		}
	}
	if want := []string{"slack_app_config.set", "slack_integration.connect", "slack_app_config.delete"}; !slices.Equal(actions, want) {
		t.Errorf("the trail holds %v", actions)
	}
}

func TestUnitInboundKnowsOnlyTheAppsItGaveAddresses(t *testing.T) {
	w := open(connecting.Installation{Commercial: credentials("shared")})
	for id, want := range map[string]string{"default": "shared", "default-gov": "", "": "", "other": "", kernel.NewULID().String(): ""} {
		app, ok, err := w.svc.Inbound(t.Context(), id)
		if err != nil || ok != (want != "") || app.ClientID != want {
			t.Errorf("the address %q names %+v, %v, %v", id, app, ok, err)
		}
	}
}

func TestUnitALostDatabaseIsAnswered(t *testing.T) {
	calls := map[string]func(*world, *testing.T, kernel.Principal) error{
		"config": func(w *world, t *testing.T, p kernel.Principal) error {
			_, err := w.svc.Config(t.Context(), p.AccountID)
			return err
		},
		"manifest": func(w *world, t *testing.T, p kernel.Principal) error {
			_, err := w.svc.Manifest(t.Context(), p.AccountID)
			return err
		},
		"set": func(w *world, t *testing.T, p kernel.Principal) error {
			_, err := w.svc.SetApp(t.Context(), p, own("new"))
			return err
		},
		"delete": func(w *world, t *testing.T, p kernel.Principal) error {
			_, err := w.svc.DeleteApp(t.Context(), p)
			return err
		},
		"count": func(w *world, t *testing.T, p kernel.Principal) error {
			_, err := w.svc.Count(t.Context(), p.AccountID)
			return err
		},
		"disconnect": func(w *world, t *testing.T, _ kernel.Principal) error {
			return w.svc.Removed(t.Context(), "default", "T1", w.now)
		},
		"redirect": func(w *world, t *testing.T, p kernel.Principal) error {
			_, err := w.svc.Redirect(t.Context(), p, connecting.Commercial)
			return err
		},
	}
	for method, reaches := range map[string][]string{
		"AppID": {"manifest", "set"}, "OwnApp": {"config", "set", "delete", "redirect"}, "SetApp": {"set"}, "ClearApp": {"delete"},
		"PruneStates": {"redirect"}, "SaveState": {"redirect"}, "Connection": {"count"}, "Disconnect": {"disconnect"},
		"DisconnectOwn": {"set", "delete"}, "Audit": {"set", "delete"},
	} {
		for _, call := range reaches {
			w, p := open(connecting.Installation{}), admin()
			w.set(t, p, "mine")
			w.store.down = method
			if err := calls[call](w, t, p); !errors.Is(err, errDown) {
				t.Errorf("%s without %s: %v", call, method, err)
			}
		}
	}
	for _, method := range []string{"TakeState", "AppByID", "Connect", "Audit"} {
		w, p := open(connecting.Installation{}), admin()
		w.set(t, p, "mine")
		state := w.start(t, p, connecting.Commercial)
		w.store.down = method
		if method == "TakeState" || method == "AppByID" {
			// The fake reports these two on a row it does not find.
			if method == "TakeState" {
				state = "gone"
			} else {
				w.store.states[0].App = kernel.NewULID().String()
			}
		}
		if _, err := w.svc.Connect(t.Context(), p, connecting.Callback{State: state, Code: "code-T1"}); !errors.Is(err, errDown) {
			t.Errorf("connect without %s: %v", method, err)
		}
	}
}

// The live chat runs post with an app made from a manifest of its own, which
// lets the test read its messages back. Every other difference would make
// the run prove another app than the one accounts make.
func TestUnitTheTestSlackManifestAddsOneScope(t *testing.T) {
	w := open(connecting.Installation{})
	text, err := w.svc.Manifest(t.Context(), admin().AccountID)
	if err != nil {
		t.Fatal(err)
	}
	var ours, tests any
	if err := errors.Join(json.Unmarshal([]byte(text), &ours), json.Unmarshal(chatlive.SlackAppManifest, &tests)); err != nil {
		t.Fatal(err)
	}
	const added = `"channels:history",`
	if scopes := at(tests, "oauth_config.scopes.bot"); strings.Count(scopes, added) != 1 || at(ours, "oauth_config.scopes.bot") != strings.Replace(scopes, added, "", 1) {
		t.Errorf("the test's app asks for %s, and infraweave's for %s", scopes, at(ours, "oauth_config.scopes.bot"))
	}
	for _, manifest := range []any{ours, tests} {
		manifest.(map[string]any)["oauth_config"].(map[string]any)["scopes"] = nil
	}
	address := regexp.MustCompile(`"https://[^"]+(/webhooks/slack/|/slack_oauth)[^"]*"`)
	plain := func(manifest any) string {
		raw, _ := json.Marshal(manifest) //nolint:errchkjson // it was decoded from JSON
		return address.ReplaceAllString(string(raw), `"$1"`)
	}
	if got, want := plain(tests), plain(ours); got != want {
		t.Errorf("beside its scope and addresses the test's manifest is\n%s\nand infraweave's\n%s", got, want)
	}
}
