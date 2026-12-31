package events

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/teamsapi"
)

// The bots the fake knows, by the name a scenario uses: two of one tenant and
// one of another.
var teamsBots = map[string]teamsapi.App{
	"installation": {Tenant: "11111111-1111-4111-8111-111111111111", ID: "22222222-2222-4222-8222-222222222222", Secret: "installation-bot-secret"},
	"own":          {Tenant: "11111111-1111-4111-8111-111111111111", ID: "33333333-3333-4333-8333-333333333333", Secret: "own-bot-secret"},
	"foreign":      {Tenant: "44444444-4444-4444-8444-444444444444", ID: "55555555-5555-4555-8555-555555555555", Secret: "foreign-bot-secret"},
}

// teamsPerson is the Entra ID of who acts in Teams.
const teamsPerson = "66666666-6666-4666-8666-666666666666"

// teamsEndpoints starts the path of every bot's messaging endpoint.
const teamsEndpoints = "/webhooks/teams/"

type object = map[string]any

// teams is the fake Microsoft of a scenario and its teams, by the name a
// scenario uses.
type teams struct {
	w     *harness.World
	fake  *teamsapi.Server
	teams map[string]*teamsapi.Team
	// sent is how many requests Teams has made, the number of the last
	// message.
	sent     int
	channels channels
	// asked is the last request of somebody, and answered what the last one was
	// answered with.
	asked object
	// first is the data of the first button that was pressed.
	first    object
	answered string
}

func registerTeams(sc *godog.ScenarioContext, w *harness.World) {
	s := &teams{w: w, teams: map[string]*teamsapi.Team{}}
	sc.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if s.fake != nil {
			_ = s.fake.Close()
		}
		return ctx, nil
	})
	s.registerMessages(sc)
	s.registerActions(sc)
	harness.ProcessOnly(sc, `^Microsoft Teams and two infraweave servers, A and B, with (a|no) bot of the installation's$`, s.start)
	harness.ProcessOnly(sc, `^the tenant of the bot "(\w+)" has the team "(\w+)" with the channels "([^"]+)"$`, s.team)
	harness.ProcessOnly(sc, `^token "(\w+)" enters the Teams bot "(\w+)" through ([AB]), and its address is kept as "(\w+)"$`, s.enter)
	harness.ProcessOnly(sc, `^token "(\w+)" makes a code that connects a team through ([AB])$`, s.code)
	harness.ProcessOnly(sc, `^the bot "(\w+)" is added to the team "(\w+)", which Teams tells "([^"]+)" through ([AB]), and is answered (\d+)$`,
		func(ctx context.Context, bot, team, address, replica string, want int) error {
			t := s.teams[team]
			t.Bots = append(t.Bots, teamsBots[bot].ID)
			s.fake.Team(*t)
			return s.send(ctx, address, replica, bot, teamsapi.Token{}, s.activity(bot, team, "conversationUpdate", object{"membersAdded": s.bot(bot)}), want)
		})
	harness.ProcessOnly(sc, `^the bot "(\w+)" is removed from the team "(\w+)", which Teams tells "([^"]+)" through ([AB]), and is answered (\d+)$`,
		func(ctx context.Context, bot, team, address, replica string, want int) error {
			t := s.teams[team]
			t.Bots = slices.DeleteFunc(t.Bots, func(id string) bool { return id == teamsBots[bot].ID })
			s.fake.Team(*t)
			return s.send(ctx, address, replica, bot, teamsapi.Token{}, s.activity(bot, team, "installationUpdate", object{"action": "remove"}), want)
		})
	harness.ProcessOnly(
		sc,
		`^in the team "(\w+)" (teamRenamed|channelCreated|channelRenamed|channelDeleted) with "(\w+)" and the name "([^"]*)", which Teams tells "([^"]+)" for the bot "(\w+)" through ([AB])$`,
		s.changes,
	)
	harness.ProcessOnly(sc, `^somebody tells the bot "(\w+)" "([^"]+)" in "(\w+)" of the team "(\w+)", which Teams tells "([^"]+)" through ([AB])$`,
		func(ctx context.Context, bot, text, channel, team, address, replica string) error {
			return s.send(ctx, address, replica, bot, teamsapi.Token{}, s.said(bot, team, channel, s.w.Resolve(text)), http.StatusOK)
		})
	harness.ProcessOnly(
		sc,
		`^a removal of the bot "(\w+)" from the team "(\w+)" that is (not signed|signed for another bot|signed for another service|of another address|of another tenant|expired) is answered (\d+) through ([AB])$`,
		s.forged,
	)
	harness.ProcessOnly(sc, `^the bot's last message in "(\w+)" says "([^"]+)"$`, func(channel, text string) error {
		all := s.fake.Messages(teamsID(channel))
		if len(all) == 0 || !strings.Contains(string(all[len(all)-1].Body), text) {
			return fmt.Errorf("%w: the channel has %+v", harness.ErrStep, all)
		}
		return nil
	})
	harness.ProcessOnly(sc, `^the teams of token "(\w+)" are eventually "([^"]*)"$`, s.are)
	harness.ProcessOnly(sc, `^the answer is an app package of the bot "(\w+)"$`, s.packed)
	harness.ProcessOnly(sc, `^the code is in no log line of A or B, audit entry, event or job$`, s.unknown)
}

// teamsID is the ID of the channel or team that a scenario names.
func teamsID(name string) string { return "19:" + strings.ToLower(name) + "@thread.tacv2" }

func (s *teams) start(ctx context.Context, installation string) (err error) {
	apps := make([]teamsapi.App, 0, len(teamsBots))
	for _, app := range teamsBots {
		apps = append(apps, app)
	}
	if s.fake, err = teamsapi.New(ctx, apps...); err != nil {
		return err
	}
	settings := object{"login_url": s.fake.URL, "metadata_url": s.fake.Metadata()}
	if installation == "a" {
		app := teamsBots["installation"]
		settings["tenant_id"], settings["app_id"], settings["client_secret"] = app.Tenant, app.ID, app.Secret
	}
	s.w.Settings["teams"] = settings
	return s.w.TwoReplicas(ctx)
}

func (s *teams) team(bot, name, channels string) {
	t := &teamsapi.Team{Tenant: teamsBots[bot].Tenant, ID: teamsID(name), Name: name, Channels: []teamsapi.Place{{ID: teamsID(name)}}}
	for channel := range strings.SplitSeq(channels, ", ") {
		t.Channels = append(t.Channels, teamsapi.Place{ID: teamsID(channel), Name: &channel})
	}
	s.teams[name] = t
	s.fake.Team(*t)
}

func (s *teams) enter(ctx context.Context, token, bot, replica, kept string) error {
	id, err := enterBot(ctx, s.w, token, replica, teamsBots[bot])
	s.w.IDs[kept] = id
	return err
}

// enterBot gives the account of token the bot app, and answers what names it in
// the address where Teams reaches it.
func enterBot(ctx context.Context, w *harness.World, token, replica string, app teamsapi.App) (string, error) {
	r, err := w.Do(ctx, replica, token, http.MethodPost, "/api/v1/teams-app-config/set", api.TeamsAppConfigInput{TenantID: app.Tenant, AppID: app.ID, ClientSecret: app.Secret})
	if err := expect(w, http.StatusOK, err); err != nil {
		return "", err
	}
	var config api.TeamsAppConfig
	if err := json.Unmarshal(r.Body, &config); err != nil {
		return "", fmt.Errorf("decode the bot: %w", err)
	}
	id, ok := strings.CutPrefix(config.MessagingEndpoint, w.Origin()+teamsEndpoints)
	if !ok || id == "" {
		return "", fmt.Errorf("%w: the bot's address is %s", harness.ErrStep, config.MessagingEndpoint)
	}
	return id, nil
}

func (s *teams) code(ctx context.Context, token, replica string) error {
	r, err := s.w.Do(ctx, replica, token, http.MethodPost, "/api/v1/teams-integration/connect-code", nil)
	if err := expect(s.w, http.StatusOK, err); err != nil {
		return err
	}
	var code api.TeamsConnectCode
	if err := json.Unmarshal(r.Body, &code); err != nil {
		return fmt.Errorf("decode the code: %w", err)
	}
	s.w.IDs["code"] = code.Code
	return nil
}

func (*teams) bot(name string) []object {
	return []object{{"id": "28:" + teamsBots[name].ID, "name": "infraweave"}}
}

// activity is what Teams tells bot of team, with changes on top.
func (s *teams) activity(bot, team, kind string, changes object) object {
	s.sent++
	tenant := s.teams[team].Tenant
	out := object{
		"type": kind, "id": fmt.Sprint(1_900_000_000_000 + s.sent), "timestamp": time.Now().UTC().Format(time.RFC3339Nano),
		"serviceUrl": s.fake.ServiceURL(), "channelId": teamsapi.Channel,
		"from":         object{"id": "29:person", "aadObjectId": teamsPerson, "name": "Ada"},
		"recipient":    s.bot(bot)[0],
		"conversation": object{"id": teamsID(team), "tenantId": tenant, "conversationType": "channel", "isGroup": true},
		"channelData":  object{"team": object{"id": teamsID(team), "name": s.teams[team].Name}, "tenant": object{"id": tenant}},
	}
	for name, value := range changes {
		out[name] = value
	}
	return out
}

func (s *teams) said(bot, team, channel, text string) object {
	tenant := s.teams[team].Tenant
	a := s.activity(bot, team, "message", object{
		"text":         "<at>infraweave</at> " + text,
		"conversation": object{"id": teamsID(channel), "tenantId": tenant, "conversationType": "channel", "isGroup": true},
		"channelData":  object{"team": object{"id": teamsID(team)}, "channel": object{"id": teamsID(channel)}, "tenant": object{"id": tenant}},
		"entities":     []object{{"type": "mention", "text": "<at>infraweave</at>", "mentioned": s.bot(bot)[0]}},
	})
	return a
}

// changes changes a team or one of its channels and tells the bot.
func (s *teams) changes(ctx context.Context, team, event, channel, name, address, bot, replica string) error {
	t := s.teams[team]
	id := teamsID(channel)
	at := slices.IndexFunc(t.Channels, func(p teamsapi.Place) bool { return p.ID == id })
	switch event {
	case "teamRenamed":
		t.Name = name
	case "channelCreated":
		t.Channels = append(t.Channels, teamsapi.Place{ID: id, Name: &name})
	case "channelRenamed":
		t.Channels[at].Name = &name
	case "channelDeleted":
		t.Channels = slices.Delete(t.Channels, at, at+1)
	}
	s.fake.Team(*t)
	return s.send(ctx, address, replica, bot, teamsapi.Token{}, s.activity(bot, team, "conversationUpdate", object{"channelData": object{
		"team": object{"id": t.ID, "name": t.Name}, "tenant": object{"id": t.Tenant}, "eventType": event, "channel": object{"id": id, "name": name},
	}}), http.StatusOK)
}

// forged is a request that Microsoft did not make, or not for this bot.
func (s *teams) forged(ctx context.Context, bot, team, how string, want int, replica string) error {
	token, a := teamsapi.Token{}, s.activity(bot, team, "installationUpdate", object{"action": "remove"})
	switch how {
	case "not signed":
		token.Key = "none"
	case "signed for another bot":
		token.Audience = teamsBots["foreign"].ID
	case "signed for another service":
		token.Key = "telephony"
		if err := s.fake.AddKey(token.Key, "telephony"); err != nil {
			return err
		}
	case "of another address":
		a["serviceUrl"] = "https://attacker.example.com/"
	case "of another tenant":
		a["conversation"].(object)["tenantId"] = teamsBots["foreign"].Tenant //nolint:forcetypeassert // activity made it
	case "expired":
		token.Expires = time.Now().Add(-6 * time.Minute)
	}
	return s.send(ctx, "default", replica, bot, token, a, want)
}

// send sends a to address as Microsoft signs it and checks the answer. The key
// "none" sends it without a token.
func (s *teams) send(ctx context.Context, address, replica, bot string, token teamsapi.Token, a object, want int) error {
	if token.Audience == "" {
		token.Audience = teamsBots[bot].ID
	}
	unsigned := token.Key == "none"
	if unsigned {
		token.Key = ""
	}
	r, err := s.fake.Signed(ctx, s.w.Base(replica)+teamsEndpoints+s.w.Resolve(address), token, a)
	if err != nil {
		return err
	}
	if unsigned {
		r.Header.Del("Authorization")
	}
	ctx, cancel := context.WithTimeout(ctx, deps.WaitLimit)
	defer cancel()
	res, err := http.DefaultClient.Do(r.WithContext(ctx))
	if err != nil {
		return fmt.Errorf("send Teams' request: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	if err != nil {
		return fmt.Errorf("read the answer to Teams: %w", err)
	}
	if res.StatusCode != want {
		return fmt.Errorf("%w: Teams was answered %d %s", harness.ErrStep, res.StatusCode, body)
	}
	s.answered = string(body)
	return nil
}

// are waits until the account of token has the teams want, each as its name
// and its channels.
func (s *teams) are(ctx context.Context, token, want string) error {
	var got string
	err := deps.Eventually(ctx, "the teams "+want, func(ctx context.Context) (bool, error) {
		r, err := s.w.Do(ctx, "B", token, http.MethodGet, "/api/v1/teams-integration", nil)
		if r.Status == http.StatusNotFound {
			got = ""
			return got == want, nil
		}
		if err != nil {
			return false, err
		}
		var in api.TeamsIntegration
		if err := json.Unmarshal(r.Body, &in); err != nil {
			return false, fmt.Errorf("decode the teams: %w", err)
		}
		all := make([]string, len(in.Teams))
		for i, t := range in.Teams {
			names := make([]string, len(t.Channels))
			for n, c := range t.Channels {
				names[n] = c.Name
			}
			all[i] = t.TeamName + ": " + strings.Join(names, ", ")
		}
		got = strings.Join(all, "; ")
		return got == want, nil
	})
	if err != nil {
		return fmt.Errorf("%w; the teams are %q", err, got)
	}
	return nil
}

func (s *teams) packed(bot string) error {
	raw := s.w.Last().Body
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return fmt.Errorf("open the app package: %w", err)
	}
	f, err := z.Open("manifest.json")
	if err != nil {
		return fmt.Errorf("open the manifest: %w", err)
	}
	defer func() { _ = f.Close() }()
	var m struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(f).Decode(&m); err != nil {
		return fmt.Errorf("decode the manifest: %w", err)
	}
	if m.ID != teamsBots[bot].ID || len(z.File) != 3 {
		return fmt.Errorf("%w: the package of %d files is of the bot %s", harness.ErrStep, len(z.File), m.ID)
	}
	return nil
}

func (s *teams) unknown(ctx context.Context) error {
	code := s.w.IDs["code"]
	for i, srv := range s.w.Servers {
		if bytes.Contains(srv.Stdout(), []byte(code)) {
			return fmt.Errorf("%w: server %d logged the code", harness.ErrStep, i+1)
		}
	}
	var held int
	if err := s.w.Row(ctx, `SELECT (SELECT count(*) FROM audit_trail_entries e WHERE strpos(e::text, $1) > 0)
		+ (SELECT count(*) FROM events e WHERE strpos(e::text, $1) > 0) + (SELECT count(*) FROM jobs e WHERE strpos(e::text, $1) > 0)`, []any{code}, &held); err != nil {
		return err
	}
	if held != 0 {
		return fmt.Errorf("%w: %d audit entries, events and jobs hold the code", harness.ErrStep, held)
	}
	return nil
}
