package joining_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
)

var errDown = errors.New("the database is down")

type code struct {
	account kernel.AccountID
	expires time.Time
}

// memory is a Store of one process. down names the method that fails.
type memory struct {
	down   string
	ids    map[kernel.AccountID]kernel.ULID
	apps   map[kernel.AccountID]joining.Credentials
	codes  map[string]code
	teams  []joining.Team
	audits []kernel.AuditEntry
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

func (m *memory) OwnApp(_ context.Context, account kernel.AccountID) (joining.App, bool, error) {
	c, ok := m.apps[account]
	return joining.App{ID: m.ids[account].String(), Account: account, Credentials: c}, ok, m.fails("OwnApp")
}

func (m *memory) AppByID(ctx context.Context, id kernel.ULID) (joining.App, bool, error) {
	for account, known := range m.ids {
		if known == id {
			return m.OwnApp(ctx, account)
		}
	}
	return joining.App{}, false, m.fails("AppByID")
}

func (m *memory) SetApp(_ context.Context, account kernel.AccountID, c joining.Credentials) error {
	m.apps[account] = c
	return m.fails("SetApp")
}

func (m *memory) ClearApp(_ context.Context, account kernel.AccountID) error {
	delete(m.apps, account)
	return m.fails("ClearApp")
}

func (m *memory) DisconnectOwn(_ context.Context, account kernel.AccountID, app string) error {
	m.teams = slices.DeleteFunc(m.teams, func(t joining.Team) bool { return t.Account == account && t.App == app })
	return m.fails("DisconnectOwn")
}

func (m *memory) Audit(_ context.Context, e kernel.AuditEntry) error {
	if e.AffectedResource.ID == "" {
		return errors.New("an audit entry of nothing")
	}
	m.audits = append(m.audits, e)
	return m.fails("Audit")
}

func (m *memory) SaveCode(_ context.Context, hash []byte, account kernel.AccountID, expires time.Time) error {
	m.codes[string(hash)] = code{account, expires}
	return m.fails("SaveCode")
}

func (m *memory) TakeCode(_ context.Context, hash []byte, now time.Time) (kernel.AccountID, bool, error) {
	c, ok := m.codes[string(hash)]
	delete(m.codes, string(hash))
	return c.account, ok && now.Before(c.expires), m.fails("TakeCode")
}

func (m *memory) PruneCodes(context.Context, time.Time) error { return m.fails("PruneCodes") }

func (m *memory) find(app, id string) int {
	return slices.IndexFunc(m.teams, func(t joining.Team) bool { return t.App == app && t.ID == id })
}

func (m *memory) ConnectTeam(_ context.Context, t joining.Team) error {
	if i := m.find(t.App, t.ID); i >= 0 && m.teams[i].Account != t.Account {
		return joining.ErrTaken
	}
	m.teams = append(slices.DeleteFunc(m.teams, func(o joining.Team) bool { return o.Account == t.Account && o.ID == t.ID }), t)
	return m.fails("ConnectTeam")
}

func (m *memory) TeamOf(_ context.Context, app, id string) (joining.Team, bool, error) {
	if i := m.find(app, id); i >= 0 {
		return m.teams[i], true, m.fails("TeamOf")
	}
	return joining.Team{}, false, m.fails("TeamOf")
}

func (m *memory) TeamWith(_ context.Context, account kernel.AccountID, channel string) (joining.Team, bool, error) {
	i := slices.IndexFunc(m.teams, func(t joining.Team) bool {
		return t.Account == account && slices.ContainsFunc(t.Channels, func(c joining.Channel) bool { return c.ID == channel })
	})
	if i < 0 {
		return joining.Team{}, false, m.fails("TeamWith")
	}
	return m.teams[i], true, m.fails("TeamWith")
}

func (m *memory) HoldTeam(_ context.Context, key joining.Key) (joining.Team, bool, error) {
	i := slices.IndexFunc(m.teams, func(t joining.Team) bool { return t.Account == key.Account && t.ID == key.Team })
	if i < 0 {
		return joining.Team{}, false, m.fails("HoldTeam")
	}
	return m.teams[i], true, m.fails("HoldTeam")
}

func (m *memory) Teams(_ context.Context, account kernel.AccountID) ([]joining.Team, error) {
	return slices.DeleteFunc(slices.Clone(m.teams), func(t joining.Team) bool { return t.Account != account }), m.fails("Teams")
}

func (m *memory) MoveTeam(_ context.Context, t joining.Team) error {
	m.teams[m.find(t.App, t.ID)].Address = t.Address
	return m.fails("MoveTeam")
}

func (m *memory) RenameTeam(_ context.Context, t joining.Team, _ time.Time) error {
	m.teams[m.find(t.App, t.ID)].Name = t.Name
	return m.fails("RenameTeam")
}

func (m *memory) DescribeTeam(_ context.Context, t joining.Team, channels []joining.Channel) error {
	i := m.find(t.App, t.ID)
	m.teams[i].Name, m.teams[i].Channels = t.Name, channels
	return m.fails("DescribeTeam")
}

func (m *memory) DeleteChannel(_ context.Context, t joining.Team, channel string) error {
	i := m.find(t.App, t.ID)
	m.teams[i].Channels = slices.DeleteFunc(slices.Clone(m.teams[i].Channels), func(c joining.Channel) bool { return c.ID == channel })
	return m.fails("DeleteChannel")
}

func (m *memory) SetChannel(ctx context.Context, t joining.Team, c joining.Channel, _ time.Time) error {
	if err := m.DeleteChannel(ctx, t, c.ID); err != nil {
		return err
	}
	i := m.find(t.App, t.ID)
	m.teams[i].Channels = append(m.teams[i].Channels, c)
	return m.fails("SetChannel")
}

func (m *memory) DisconnectTeam(_ context.Context, app, id string, at time.Time) error {
	m.teams = slices.DeleteFunc(m.teams, func(t joining.Team) bool { return t.App == app && t.ID == id && !at.Before(t.ConnectedAt) })
	return m.fails("DisconnectTeam")
}

// described is what the bot API answers of every team.
type described struct {
	channels []joining.Channel
	refusal  error
	asked    []string
}

func (d *described) TeamName(_ context.Context, app joining.App, address, team string) (string, error) {
	d.asked = append(d.asked, app.AppID+" at "+address)
	return "Team " + team, d.refusal
}

func (d *described) Channels(context.Context, joining.App, string, string) ([]joining.Channel, error) {
	return d.channels, d.refusal
}

const (
	tenant = "11111111-1111-4111-8111-111111111111"
	shared = "22222222-2222-4222-8222-222222222222"
	mine   = "33333333-3333-4333-8333-333333333333"
	where  = "https://smba.example.com/teams"
	team   = "19:general@thread.tacv2"
)

type world struct {
	store     *memory
	microsoft *described
	now       time.Time
	jobs      []joining.Key
	svc       *joining.Service
}

func open(installation bool) *world {
	w := &world{
		store:     &memory{ids: map[kernel.AccountID]kernel.ULID{}, apps: map[kernel.AccountID]joining.Credentials{}, codes: map[string]code{}},
		microsoft: &described{channels: []joining.Channel{{ID: team, Name: "General"}, {ID: "19:deploys@thread.tacv2", Name: "deploys"}}},
		now:       time.Unix(1_800_000_000, 0),
	}
	d := joining.Deps{
		Store: w.store, Microsoft: w.microsoft, Public: "https://iw.example.com/", Version: "1.2.3",
		// A step that fails takes back what the ones before it did.
		Atomic: func(ctx context.Context, run func(context.Context) error) error {
			codes, teams, jobs := make(map[string]code, len(w.store.codes)), slices.Clone(w.store.teams), len(w.jobs)
			for hash, c := range w.store.codes {
				codes[hash] = c
			}
			err := run(ctx)
			if err != nil {
				w.store.codes, w.store.teams, w.jobs = codes, teams, w.jobs[:jobs]
			}
			return err
		},
		Enqueue: func(_ context.Context, key joining.Key) error { w.jobs = append(w.jobs, key); return nil },
		Now:     func() time.Time { return w.now },
	}
	if installation {
		d.Installation = &joining.Credentials{Tenant: tenant, AppID: shared, Secret: crypt.NewValue([]byte("shared-secret")), Cloud: joining.Commercial}
	}
	w.svc = joining.New(d)
	return w
}

func admin() kernel.Principal {
	return kernel.Principal{AccountID: kernel.AccountID{ULID: kernel.NewULID()}, ActorID: kernel.NewULID(), Login: "ada", Source: "oidc", Identity: "ada"}
}

func own() joining.Input {
	return joining.Input{Tenant: tenant, AppID: mine, Secret: "my-secret", Cloud: "GCC"}
}

func (w *world) app(t *testing.T, id string) joining.App {
	t.Helper()
	app, ok, err := w.svc.Inbound(t.Context(), id)
	if err != nil || !ok {
		t.Fatalf("no bot is at %s: %v", id, err)
	}
	return app
}

func (w *world) mine(t *testing.T, p kernel.Principal) joining.App {
	t.Helper()
	c, err := w.svc.SetApp(t.Context(), p, own())
	if err != nil {
		t.Fatal(err)
	}
	return w.app(t, c.Endpoint[strings.LastIndex(c.Endpoint, "/")+1:])
}

func (w *world) hear(t *testing.T, app joining.App, e joining.Event) string {
	t.Helper()
	if e.Team == "" {
		e.Team = team
	}
	if e.Address == "" {
		e.Address = where
	}
	if e.At.IsZero() {
		e.At = w.now
	}
	e.User = "the-person"
	said, err := w.svc.Hear(t.Context(), app, e)
	if err != nil {
		t.Fatal(err)
	}
	return said
}

func (w *world) code(t *testing.T, p kernel.Principal) string {
	t.Helper()
	c, err := w.svc.CreateCode(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	return c.Text
}

// work runs the jobs that wait.
func (w *world) work(t *testing.T) {
	t.Helper()
	for _, key := range w.jobs {
		if err := w.svc.Refresh(t.Context(), job(key)); err != nil {
			t.Fatal(err)
		}
	}
	w.jobs = nil
}

func job(key joining.Key) queue.Job {
	raw, _ := json.Marshal(key) //nolint:errchkjson // an ID and a string always encode
	return queue.Job{Account: key.Account.ULID, Payload: raw}
}

// listed is every team of p's account with its channels.
func (w *world) listed(t *testing.T, p kernel.Principal) string {
	t.Helper()
	teams, err := w.svc.Teams(t.Context(), p.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(teams))
	for _, one := range teams {
		names := make([]string, 0, len(one.Channels))
		for _, c := range one.Channels {
			names = append(names, c.Name)
		}
		out = append(out, fmt.Sprintf("%s through %s: %s", one.Name, one.App, strings.Join(names, ", ")))
	}
	return strings.Join(out, "; ")
}

func TestUnitAnAccountsOwnBotWinsOverTheInstallations(t *testing.T) {
	w, p := open(true), admin()
	before, err := w.svc.Config(t.Context(), p.AccountID)
	id := w.store.ids[p.AccountID].String()
	endpoint := "https://iw.example.com/webhooks/teams/" + id
	if err != nil || before != (joining.Config{Tenant: tenant, AppID: shared, Cloud: joining.Commercial, Endpoint: endpoint}) {
		t.Errorf("the installation's bot reads %+v, %v", before, err)
	}
	if _, ok, err := w.svc.Inbound(t.Context(), id); ok || err != nil {
		t.Errorf("a bot without credentials is found: %v, %v", ok, err)
	}
	after, err := w.svc.SetApp(t.Context(), p, own())
	if err != nil || after != (joining.Config{Tenant: tenant, AppID: mine, Cloud: joining.GCC, Endpoint: endpoint, CanUpdate: true, CanDelete: true}) {
		t.Errorf("the account's bot reads %+v, %v", after, err)
	}
	if app := w.app(t, id); app.AppID != mine || app.Account != p.AccountID || !app.Own() || string(app.Secret.Reveal()) != "my-secret" {
		t.Errorf("the address %s is %+v's", id, app)
	}
	if app := w.app(t, joining.DefaultApp); app.AppID != shared || app.Own() {
		t.Errorf("the default address is %+v's", app)
	}
	if c, err := w.svc.Config(t.Context(), admin().AccountID); err != nil || c.AppID != shared {
		t.Errorf("another account uses %+v, %v", c, err)
	}
	if c, err := w.svc.DeleteApp(t.Context(), p); err != nil || c != before {
		t.Errorf("without its bot the account uses %+v, %v", c, err)
	}
	if _, err := w.svc.DeleteApp(t.Context(), p); !errors.Is(err, joining.ErrNoApp) {
		t.Errorf("deleting the bot twice: %v", err)
	}
	if c, err := open(false).svc.Config(t.Context(), p.AccountID); err != nil || c.AppID != "" || !c.CanUpdate {
		t.Errorf("no bot at all reads %+v, %v", c, err)
	}
	for _, e := range w.store.audits {
		if e.AffectedResource.Type != "EXTERNAL_INTEGRATION" || strings.Contains(string(e.AffectedResource.Metadata), "my-secret") {
			t.Errorf("the audit trail holds %+v", e)
		}
	}
	if len(w.store.audits) != 2 || w.store.audits[0].Action != "teams_app_config.set" || w.store.audits[1].Action != "teams_app_config.delete" {
		t.Errorf("the audit trail holds %+v", w.store.audits)
	}
}

func TestUnitABotsCredentialsAreChecked(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(*joining.Input)
		field  string
	}{
		"no tenant":         {func(in *joining.Input) { in.Tenant = "" }, "/tenantID"},
		"a tenant's domain": {func(in *joining.Input) { in.Tenant = "contoso.example.com" }, "/tenantID"},
		"no app":            {func(in *joining.Input) { in.AppID = "infraweave" }, "/appID"},
		"no secret":         {func(in *joining.Input) { in.Secret = "  " }, "/clientSecret"},
		"another cloud":     {func(in *joining.Input) { in.Cloud = "GCC_HIGH" }, "/cloud"},
	} {
		in := own()
		tc.change(&in)
		_, err := open(true).svc.SetApp(t.Context(), admin(), in)
		refused, ok := errors.AsType[*kernel.Invalid](err)
		if !ok || len(refused.Errors) != 1 || refused.Errors[0].Pointer != tc.field {
			t.Errorf("%s: %v", name, err)
		}
	}
	in := own()
	in.Tenant, in.Cloud = " "+strings.ToUpper(tenant)+" ", ""
	if c, err := open(true).svc.SetApp(t.Context(), admin(), in); err != nil || c.Tenant != tenant || c.Cloud != joining.Commercial {
		t.Errorf("a tenant with spaces and no cloud reads %+v, %v", c, err)
	}
}

func TestUnitAddingTheAccountsBotRecordsTheTeamsChannels(t *testing.T) {
	w, p := open(true), admin()
	app := w.mine(t, p)
	if said := w.hear(t, app, joining.Event{Kind: joining.Added, TeamName: "Platform"}); said != "" {
		t.Errorf("the bot said %q", said)
	}
	w.work(t)
	want := "Team " + team + " through " + app.ID + ": General, deploys"
	if got := w.listed(t, p); got != want {
		t.Errorf("the account has %q, want %q", got, want)
	}
	if !slices.Equal(w.microsoft.asked, []string{mine + " at " + where}) {
		t.Errorf("Microsoft was asked as %v", w.microsoft.asked)
	}
	if last := w.store.audits[len(w.store.audits)-1]; last.Action != "teams_integration.connect" || last.Actor.Username != "teams::the-person" {
		t.Errorf("the audit trail ends with %+v", last)
	}
	w.hear(t, app, joining.Event{Kind: joining.Added})
	if len(w.jobs) != 1 {
		t.Errorf("a bot that was added to another channel left %d jobs", len(w.jobs))
	}
	w.hear(t, app, joining.Event{Kind: joining.ChannelSet, Channel: joining.Channel{ID: "19:new@thread.tacv2", Name: "new"}})
	w.hear(t, app, joining.Event{Kind: joining.ChannelSet, Channel: joining.Channel{ID: "19:deploys@thread.tacv2", Name: "releases"}})
	w.hear(t, app, joining.Event{Kind: joining.Renamed, TeamName: "Platform"})
	if got := w.listed(t, p); got != "Platform through "+app.ID+": General, new, releases" {
		t.Errorf("after a new channel and new names the account has %q", got)
	}
	w.hear(t, app, joining.Event{Kind: joining.ChannelDeleted, Channel: joining.Channel{ID: "19:new@thread.tacv2"}})
	w.hear(t, app, joining.Event{Kind: joining.Removed, At: w.now.Add(-time.Minute)})
	if got := w.listed(t, p); got != "Platform through "+app.ID+": General, releases" {
		t.Errorf("after a deleted channel and an old removal the account has %q", got)
	}
	w.hear(t, app, joining.Event{Kind: joining.Removed})
	if got := w.listed(t, p); got != "" {
		t.Errorf("after the removal the account has %q", got)
	}
}

func TestUnitTheAccountsBotConnectsATeamItIsAlreadyIn(t *testing.T) {
	w, p := open(false), admin()
	app := w.mine(t, p)
	w.hear(t, app, joining.Event{Kind: joining.Said, Text: "help"})
	w.work(t)
	if got := w.listed(t, p); !strings.HasSuffix(got, ": General, deploys") {
		t.Errorf("after a mention the account has %q", got)
	}
	w.hear(t, app, joining.Event{Kind: joining.Said, Text: "help", Address: "https://smba.example.org/emea"})
	if got := w.store.teams[0].Address; got != "https://smba.example.org/emea" {
		t.Errorf("a team whose address moved is still at %s", got)
	}
}

func TestUnitTheInstallationsBotSaysHowToConnect(t *testing.T) {
	w := open(true)
	app := w.app(t, joining.DefaultApp)
	for _, e := range []joining.Event{
		{Kind: joining.Added}, {Kind: joining.Said, Text: "help"}, {Kind: joining.Said, Text: "trigger production"}, {Kind: joining.Said, Text: "connect"},
	} {
		if said := w.hear(t, app, e); !strings.Contains(said, "@infraweave connect <code>") {
			t.Errorf("%s %q is answered %q", e.Kind, e.Text, said)
		}
	}
	for _, kind := range []joining.Kind{joining.Removed, joining.Renamed, joining.ChannelSet, joining.ChannelDeleted} {
		if said := w.hear(t, app, joining.Event{Kind: kind}); said != "" {
			t.Errorf("%s is answered %q", kind, said)
		}
	}
	if len(w.store.teams) != 0 || len(w.jobs) != 0 || len(w.store.audits) != 0 {
		t.Errorf("a team nobody connected left %+v", w.store.teams)
	}
}

func TestUnitACodeConnectsOneTeamOnce(t *testing.T) {
	w, p, other := open(true), admin(), admin()
	app := w.app(t, joining.DefaultApp)
	created, err := w.svc.CreateCode(t.Context(), p)
	if err != nil || len(created.Text) < 26 || created.Expires != w.now.Add(10*time.Minute) {
		t.Fatalf("CreateCode = %+v, %v", created, err)
	}
	for hash := range w.store.codes {
		if strings.Contains(hash, created.Text) || strings.Contains(created.Text, hash) {
			t.Error("the code is kept as it is")
		}
	}
	if said := w.hear(t, app, joining.Event{Kind: joining.Said, Text: "Connect " + strings.ToLower(created.Text)}); !strings.Contains(said, "is connected to infraweave") {
		t.Errorf("the code is answered %q", said)
	}
	w.work(t)
	if got := w.listed(t, p); got != "Team "+team+" through default: General, deploys" {
		t.Errorf("the account has %q", got)
	}
	if got := w.listed(t, other); got != "" {
		t.Errorf("another account has %q", got)
	}
	if said := w.hear(
		t,
		app,
		joining.Event{Kind: joining.Said, Team: "19:second@thread.tacv2", Text: "connect " + created.Text},
	); !strings.Contains(said, "code") ||
		strings.Contains(said, created.Text) {
		t.Errorf("a code that was used is answered %q", said)
	}
	unused := w.code(t, other)
	if said := w.hear(t, app, joining.Event{Kind: joining.Said, Text: "connect " + unused}); !strings.Contains(said, "already") {
		t.Errorf("a connected team is answered %q", said)
	}
	if got := w.listed(t, other); got != "" {
		t.Errorf("a connected team moved: %q", got)
	}
	if said := w.hear(t, app, joining.Event{Kind: joining.Said, Team: "19:second@thread.tacv2", Text: "connect " + unused}); !strings.Contains(said, "is connected to infraweave") {
		t.Errorf("a code that connected nothing yet is answered %q", said)
	}
	late := w.code(t, p)
	w.now = w.now.Add(10 * time.Minute)
	if said := w.hear(t, app, joining.Event{Kind: joining.Said, Team: "19:third@thread.tacv2", Text: "connect " + late}); !strings.Contains(said, "code") {
		t.Errorf("a code that expired is answered %q", said)
	}
	if len(w.store.teams) != 2 {
		t.Errorf("the teams are %+v", w.store.teams)
	}
	for _, e := range w.store.audits {
		if raw := fmt.Sprintf("%+v %s %s", e, e.AffectedResource.Metadata, e.Body); strings.Contains(raw, created.Text) || strings.Contains(raw, late) {
			t.Errorf("the audit trail holds a code: %s", raw)
		}
	}
}

func TestUnitOnlyTheInstallationsBotNeedsACode(t *testing.T) {
	w, p := open(true), admin()
	unused := w.code(t, p)
	app := w.mine(t, p)
	if _, err := w.svc.CreateCode(t.Context(), p); !errors.Is(err, joining.ErrOwnApp) {
		t.Errorf("a code for the account's own bot: %v", err)
	}
	// The own bot belongs to its account, whatever a person sends to it.
	if said := w.hear(t, app, joining.Event{Kind: joining.Said, Text: "connect " + w.code(t, admin())}); !strings.Contains(said, "already") {
		t.Errorf("a code sent to the account's own bot is answered %q", said)
	}
	if w.store.teams[0].Account != p.AccountID {
		t.Error("another account's code took the team of the account's own bot")
	}
	// A code from before the account had its bot connects nothing with the
	// installation's.
	if said := w.hear(
		t,
		w.app(t, joining.DefaultApp),
		joining.Event{Kind: joining.Said, Team: "19:second@thread.tacv2", Text: "connect " + unused},
	); !strings.Contains(
		said,
		"own bot",
	) {
		t.Errorf("an old code is answered %q", said)
	}
	if _, err := open(false).svc.CreateCode(t.Context(), p); !errors.Is(err, joining.ErrNoApp) {
		t.Errorf("a code without any bot: %v", err)
	}
}

func TestUnitAnotherBotEndsTheConnectionsOfTheLast(t *testing.T) {
	w, p := open(true), admin()
	w.hear(t, w.mine(t, p), joining.Event{Kind: joining.Added})
	if _, err := w.svc.SetApp(t.Context(), p, own()); err != nil || len(w.store.teams) != 1 {
		t.Errorf("the same bot with a new secret left %+v, %v", w.store.teams, err)
	}
	in := own()
	in.AppID = shared
	if _, err := w.svc.SetApp(t.Context(), p, in); err != nil || len(w.store.teams) != 0 {
		t.Errorf("another bot left %+v, %v", w.store.teams, err)
	}
}

func TestUnitReadingTheChannelsIsTriedAgainOnlyWhenItMayWork(t *testing.T) {
	w, p := open(false), admin()
	app := w.mine(t, p)
	w.hear(t, app, joining.Event{Kind: joining.Added})
	key := w.jobs[0]
	for name, tc := range map[string]struct {
		refusal   error
		permanent bool
	}{
		"Microsoft is down":   {&port.ChatError{System: "Teams", Code: "HTTP 503", Later: true}, false},
		"the bot was removed": {&port.ChatError{System: "Teams", Code: "BotNotInConversationRoster"}, true},
	} {
		w.microsoft.refusal = tc.refusal
		err := w.svc.Refresh(t.Context(), job(key))
		if err == nil || (queue.Job{Attempt: 1, MaxAttempts: 5}).Ends(err) != tc.permanent {
			t.Errorf("%s: %v", name, err)
		}
	}
	w.microsoft.refusal = nil
	if err := w.svc.Refresh(t.Context(), job(joining.Key{Account: p.AccountID, Team: "19:gone@thread.tacv2"})); err != nil {
		t.Errorf("a team that is no longer connected: %v", err)
	}
	if err := w.svc.Refresh(t.Context(), queue.Job{Payload: []byte(`{}`)}); !(queue.Job{Attempt: 1, MaxAttempts: 5}).Ends(err) {
		t.Errorf("a job that names no team: %v", err)
	}
	if err := w.svc.Refresh(t.Context(), queue.Job{Account: kernel.NewULID(), Payload: job(key).Payload}); err == nil {
		t.Error("a job read another account's team")
	}
	w.store.apps = map[kernel.AccountID]joining.Credentials{}
	if err := w.svc.Refresh(t.Context(), job(key)); err != nil {
		t.Errorf("a bot that is gone: %v", err)
	}
}

func TestUnitNoChangeOutlivesAFailureOfTheStore(t *testing.T) {
	for _, tc := range []struct{ method, does string }{
		{"AppID", "config"},
		{"OwnApp", "config"},
		{"SetApp", "set"},
		{"OwnApp", "delete"},
		{"OwnApp", "code"},
		{"PruneCodes", "code"},
		{"SaveCode", "code"},
		{"Audit", "code"},
		{"OwnApp", "package"},
		{"TeamOf", "add"},
		{"ConnectTeam", "add"},
		{"Audit", "add"},
		{"TakeCode", "connect"},
		{"OwnApp", "connect"},
		{"MoveTeam", "move"},
		{"RenameTeam", "rename"},
		{"SetChannel", "channel"},
		{"DeleteChannel", "drop"},
		{"DisconnectTeam", "remove"},
		{"HoldTeam", "refresh"},
		{"AppByID", "refresh"},
		{"DescribeTeam", "refresh"},
	} {
		t.Run(tc.does+" without "+tc.method, func(t *testing.T) {
			w, p := open(true), admin()
			text := w.code(t, p)
			app := w.mine(t, p)
			ctx := t.Context()
			e := joining.Event{Team: team, Address: where, At: w.now, User: "the-person"}
			if tc.does != "add" {
				e.Kind = joining.Added
				if _, err := w.svc.Hear(ctx, app, e); err != nil {
					t.Fatal(err)
				}
			}
			if tc.method == "AppByID" {
				w.store.ids = map[kernel.AccountID]kernel.ULID{}
			}
			w.store.down = tc.method
			hear := func(kind joining.Kind, app joining.App) error {
				e.Kind = kind
				_, err := w.svc.Hear(ctx, app, e)
				return err
			}
			err := map[string]func() error{
				"config":  func() error { _, err := w.svc.Config(ctx, p.AccountID); return err },
				"set":     func() error { _, err := w.svc.SetApp(ctx, p, own()); return err },
				"delete":  func() error { _, err := w.svc.DeleteApp(ctx, p); return err },
				"code":    func() error { _, err := w.svc.CreateCode(ctx, admin()); return err },
				"package": func() error { _, err := w.svc.Package(ctx, p.AccountID); return err },
				"add":     func() error { return hear(joining.Added, app) },
				"connect": func() error {
					e.Text = "connect " + text
					return hear(joining.Said, joining.App{ID: joining.DefaultApp})
				},
				"move":    func() error { e.Address = "https://smba.example.org"; return hear(joining.Said, app) },
				"rename":  func() error { e.TeamName = "New"; return hear(joining.Renamed, app) },
				"channel": func() error { e.Channel.ID = "19:x"; return hear(joining.ChannelSet, app) },
				"drop":    func() error { e.Channel.ID = "19:x"; return hear(joining.ChannelDeleted, app) },
				"remove":  func() error { return hear(joining.Removed, app) },
				"refresh": func() error { return w.svc.Refresh(ctx, job(joining.Key{Account: p.AccountID, Team: team})) },
			}[tc.does]()
			if !errors.Is(err, errDown) {
				t.Errorf("answered %v", err)
			}
		})
	}
}
