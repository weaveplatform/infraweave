package chat

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/buildinputs"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/releases"
	"github.com/weaveplatform/infraweave/test/slackapi"
	"github.com/weaveplatform/infraweave/test/teamsapi"
)

// person does at the fake of a service what the operator is told, and answers
// a question about what the service shows only after looking there.
type person struct {
	t *testing.T
	// base is where the public address leads.
	base string
	// typed are the credentials, by a part of their question.
	typed map[string]string
	// does are what to do for a part of an instruction, and sees whether what
	// a question asks about is so.
	does map[string]func(text string) error
	sees map[string]func() (bool, error)
	// told is what the last request was answered.
	told []byte
	said strings.Builder
}

func (p *person) Say(text string) {
	p.said.WriteString(text + "\n")
	p.t.Log(text)
	for part, do := range p.does {
		if strings.Contains(text, part) {
			if err := do(text); err != nil {
				p.t.Errorf("%s: %v", part, err)
			}
		}
	}
}

func (p *person) Ask(ctx context.Context, question string) (string, error) {
	p.said.WriteString(question + "\n")
	p.t.Log(question)
	for part, value := range p.typed {
		if strings.HasPrefix(question, part) {
			return value, nil
		}
	}
	if strings.Contains(question, "GCC") || strings.Contains(question, "Keep waiting?") {
		return "no", nil
	}
	for part, look := range p.sees {
		if !strings.Contains(question, part) {
			continue
		}
		if err := deps.Eventually(ctx, part, func(context.Context) (bool, error) { return look() }); err != nil {
			p.t.Error(err)
			return "no", nil
		}
		if strings.Contains(question, "[only/") {
			return "only", nil
		}
		return "yes", nil
	}
	p.t.Errorf("nobody can answer: %s", question)
	return "no", nil
}

func (p *person) Secret(ctx context.Context, question string) (string, error) {
	return p.Ask(ctx, question)
}

// send sends what the service sends, and answers what it is answered.
func (p *person) send(r *http.Request, err error) error {
	if err != nil {
		return err
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		return err
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	p.told = body
	if err == nil && res.StatusCode != http.StatusOK {
		err = fmt.Errorf("answered %d %s", res.StatusCode, body) //nolint:err113 // told once
	}
	return err
}

// whole runs the check of service with settings that lead to its fake, and
// answers the result file.
func whole(t *testing.T, service string, settings map[string]any, meet func(base string) *person) string {
	t.Helper()
	if err := deps.DockerReachable(t.Context()); err != nil {
		if os.Getenv(sqltest.RequireDocker) == "1" {
			t.Fatal(err)
		}
		t.Skip(err)
	}
	root := repofiles.Root(t)
	// The processes are built from packages this test does not import, so
	// their files are named to Go's test cache.
	for _, pkg := range []string{"./cmd/infraweave", "./test/acceptance/testdata/forward"} {
		list := exec.CommandContext(t.Context(), "go", buildinputs.Args(pkg)...)
		list.Dir, list.Env = root, append(os.Environ(), "GOWORK=off")
		out, err := list.Output()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := buildinputs.Stat(bytes.NewReader(out)); err != nil {
			t.Fatal(err)
		}
	}
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listen := l.Addr().String()
	_ = l.Close()
	p, dir := meet("http://"+listen), t.TempDir()
	tool := tools(root, p)
	tool.Environ, tool.Commands = os.Environ, command.Exec{}
	tool.Sections = map[string]map[string]any{service: settings, "vendors": releases.Serve(t)}
	err = Run(t.Context(), Settings{Service: service, PublicURL: "https://chat.example.com", Listen: listen, ResultDirectory: dir}, tool)
	files, globErr := filepath.Glob(filepath.Join(dir, "*"))
	if err != nil || globErr != nil || len(files) != 1 {
		t.Fatalf("the check ended with %v and left %v", err, files)
	}
	raw, err := repofiles.Read(t, files[0])
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s", raw)
	return string(raw)
}

func contains(body []byte, parts ...string) bool {
	for _, part := range parts {
		if !bytes.Contains(body, []byte(part)) {
			return false
		}
	}
	return true
}

var identifier = regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}|19:|C0CHECK|T0CHECK|U0GRACE|grace|Grace|Platform|example\.com|127\.0\.0\.1|client|-secret`)

func TestAccSlackIsCheckedFromAnAppToItsRemoval(t *testing.T) {
	app := slackapi.App{ClientID: "check-client", ClientSecret: "check-client-secret", SigningSecret: "check-signing-secret"}
	fake, err := slackapi.New(t.Context(), app)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fake.Close() }()
	const team, channel, user = "T0CHECK", "C0CHECK", "U0GRACE"
	fake.Channel(channel, "check")
	about, err := json.Marshal(object{
		"id": user, "team_id": team, "is_stranger": false, "deleted": false, "real_name": "grace", "tz": "Europe/London",
		"is_admin": false, "is_owner": false, "is_primary_owner": false, "is_restricted": false, "is_ultra_restricted": false, "profile": object{"display_name": "grace"},
	})
	if err != nil {
		t.Fatal(err)
	}
	fake.User(user, about)
	var p *person
	var address string
	sent := 0
	ask := func(contentType, body string) error {
		return p.send(slackapi.Signed(t.Context(), address, app.SigningSecret, contentType, []byte(body), time.Now()))
	}
	form := func(v url.Values) error { return ask(slackapi.Form, v.Encode()) }
	says := func(text string) func(string) error {
		return func(string) error {
			sent++
			return form(url.Values{
				"command": {"/infraweave"}, "text": {text}, "team_id": {team}, "channel_id": {channel}, "user_id": {user}, "user_name": {"grace"},
				"trigger_id": {fmt.Sprint("trigger-", sent)}, "response_url": {fmt.Sprint(fake.URL, "/commands/", sent)},
			})
		}
	}
	presses := func(action string) func(string) error {
		return func(string) error {
			sent++
			all := fake.Messages(channel)
			if len(all) == 0 {
				return errors.New("the channel is empty") //nolint:err113 // told once
			}
			last := all[len(all)-1]
			value, ok := valueOf(last.Body, action)
			if !ok {
				return fmt.Errorf("no button %s in %s", action, last.Body) //nolint:err113 // told once
			}
			payload, err := json.Marshal(object{
				"type": "block_actions", "trigger_id": fmt.Sprint("trigger-", sent), "team": object{"id": team}, "channel": object{"id": channel},
				"user": object{"id": user, "username": "grace"}, "message": object{"ts": last.Timestamp},
				"response_url": fmt.Sprint(fake.URL, "/actions/", sent), "actions": []object{{"action_id": action, "value": value}},
			})
			if err != nil {
				return err
			}
			return form(url.Values{"payload": {string(payload)}})
		}
	}
	// answered is whether the last answer says text to who.
	answered := func(who, text string) func() (bool, error) {
		return func() (bool, error) {
			all := fake.Answers()
			return len(all) > 0 && contains(all[len(all)-1].Body, `"`+who+`"`, text), nil
		}
	}
	// shows is whether the channel has one message, changed in place, with
	// parts.
	shows := func(want bool, parts ...string) func() (bool, error) {
		return func() (bool, error) {
			all := fake.Messages(channel)
			return len(all) == 1 && all[0].Edits > 0 && contains(all[0].Body, parts...) == want, nil
		}
	}
	got := whole(t, "slack", map[string]any{"url": fake.URL, "answers_url": fake.URL}, func(base string) *person {
		p = &person{
			t: t, base: base,
			typed: map[string]string{"Client ID": app.ClientID, "Client Secret": app.ClientSecret, "Signing Secret": app.SigningSecret},
			does: map[string]func(string) error{
				"The app's manifest is in this file": func(text string) error {
					raw, err := repofiles.Read(t, strings.TrimSpace(strings.Split(text, "\n")[2]))
					path := regexp.MustCompile(`https://chat\.example\.com(/webhooks/slack/\w+)`).FindSubmatch(raw)
					if err != nil || path == nil {
						return fmt.Errorf("the manifest is %s, %w", raw, err)
					}
					address = base + string(path[1])
					return nil
				},
				"beside the Request URL": func(string) error {
					return ask(slackapi.JSON, `{"type":"url_verification","challenge":"abc","token":"t"}`)
				},
				"open this address": func(text string) error {
					at, err := url.Parse(strings.TrimSpace(text[strings.LastIndex(text, "\n"):]))
					if err != nil {
						return err
					}
					fake.Accept("the-code", slackapi.Team{ID: team, Name: "Platform", Token: "check-token"})
					r, err := http.NewRequestWithContext(
						t.Context(),
						http.MethodGet,
						base+"/slack_oauth?"+url.Values{"code": {"the-code"}, "state": {at.Query().Get("state")}}.Encode(),
						http.NoBody,
					)
					return p.send(r, err)
				},
				"/infraweave subscribe chat-check":   says("subscribe chat-check"),
				"/infraweave unsubscribe chat-check": says("unsubscribe chat-check"),
				"choose Show planned changes":        presses(showChanges),
				"choose Hide planned changes":        presses(hideChanges),
				"choose Confirm":                     presses(confirm),
				"Remove the app from the workspace": func(string) error {
					return ask(slackapi.JSON, fmt.Sprintf(`{"type":"event_callback","team_id":%q,"event_time":%d,"event":{"type":"app_uninstalled"}}`, team, time.Now().Unix()))
				},
			},
			sees: map[string]func() (bool, error){
				"Did Slack create the app":   func() (bool, error) { return address != "", nil },
				"Verified?":                  func() (bool, error) { return true, nil },
				"not allowed to read":        answered("ephemeral", "not allowed to read"),
				`"Subscribed to chat-check"`: answered("in_channel", "Subscribed to chat-check"),
				"exactly one message":        shows(true, "#ECB22E", confirm, discard),
				"terraform_data.check?":      shows(true, "terraform_data.check"),
				"Is the list gone again?":    shows(false, "terraform_data.check"),
				"not allowed to write":       answered("ephemeral", "not allowed to write"),
				"now say FINISHED":           shows(true, "FINISHED"),
			},
		}
		return p
	})
	if !strings.Contains(got, "12 passed, 0 failed, 0 not seen, 0 not run") || identifier.MatchString(got) {
		t.Errorf("the result names %q:\n%s", identifier.FindString(got), got)
	}
	if said := p.said.String(); strings.Contains(said, app.ClientSecret) || strings.Contains(said, app.SigningSecret) {
		t.Error("a secret was shown")
	}
}

// valueOf is the data of the button action in a message.
func valueOf(body []byte, action string) (string, bool) {
	var in any
	if json.Unmarshal(body, &in) != nil {
		return "", false
	}
	var find func(any) (string, bool)
	find = func(v any) (string, bool) {
		var inside []any
		switch v := v.(type) {
		case []any:
			inside = v
		case object:
			if value, ok := v["value"].(string); ok && v["action_id"] == action {
				return value, true
			}
			for _, one := range v {
				inside = append(inside, one)
			}
		}
		for _, one := range inside {
			if value, ok := find(one); ok {
				return value, true
			}
		}
		return "", false
	}
	return find(in)
}

func TestAccTeamsIsCheckedFromABotToItsRemoval(t *testing.T) {
	app := teamsapi.App{Tenant: "11111111-1111-4111-8111-111111111111", ID: "22222222-2222-4222-8222-222222222222", Secret: "check-bot-secret"}
	fake, err := teamsapi.New(t.Context(), app)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fake.Close() }()
	const channel, somebody, entra = "19:check@thread.tacv2", "29:grace", "66666666-6666-4666-8666-666666666666"
	name := "Check"
	team := teamsapi.Team{Tenant: app.Tenant, ID: "19:team@thread.tacv2", Name: "Platform", Channels: []teamsapi.Place{{ID: "19:team@thread.tacv2"}, {ID: channel, Name: &name}}}
	fake.Team(team)
	about, err := json.Marshal(object{"id": somebody, "aadObjectId": entra, "name": "Grace", "userRole": "user", "tenantId": app.Tenant, "userPrincipalName": "grace"})
	if err != nil {
		t.Fatal(err)
	}
	fake.Member(entra, about)
	fake.Member(somebody, about)
	var p *person
	var address string
	sent := 0
	bot := object{"id": "28:" + app.ID, "name": "infraweave"}
	activity := func(kind string, changes object) error {
		sent++
		a := object{
			"type": kind, "id": fmt.Sprint(1_900_000_000_000 + sent), "timestamp": time.Now().UTC().Format(time.RFC3339Nano),
			"serviceUrl": fake.ServiceURL(), "channelId": teamsapi.Channel, "recipient": bot,
			"from":         object{"id": somebody, "aadObjectId": entra, "name": "Grace"},
			"conversation": object{"id": channel, "tenantId": app.Tenant, "conversationType": "channel", "isGroup": true},
			"channelData":  object{"team": object{"id": team.ID, "name": team.Name}, "channel": object{"id": channel}, "tenant": object{"id": app.Tenant}},
		}
		for name, value := range changes {
			a[name] = value
		}
		return p.send(fake.Signed(t.Context(), address, teamsapi.Token{Audience: app.ID}, a))
	}
	// inTeam is an activity of the team itself rather than of a channel.
	inTeam := func(changes object) error {
		changes["conversation"] = object{"id": team.ID, "tenantId": app.Tenant, "conversationType": "channel", "isGroup": true}
		changes["channelData"] = object{"team": object{"id": team.ID, "name": team.Name}, "tenant": object{"id": app.Tenant}}
		kind := "conversationUpdate"
		if changes["action"] != nil {
			kind = "installationUpdate"
		}
		return activity(kind, changes)
	}
	// split are the messages about runs, and those for a command.
	split := func() (runs, answers []teamsapi.Message) {
		for _, m := range fake.Messages(channel) {
			if contains(m.Body, `"attachments"`) {
				runs = append(runs, m)
			} else {
				answers = append(answers, m)
			}
		}
		return runs, answers
	}
	says := func(text string, thread bool) func(string) error {
		return func(string) error {
			in := channel
			if runs, _ := split(); thread && len(runs) > 0 {
				in += ";messageid=" + runs[0].ID
			}
			return activity("message", object{
				"text": "<at>infraweave</at> " + text, "entities": []object{{"type": "mention", "text": "<at>infraweave</at>", "mentioned": bot}},
				"conversation": object{"id": in, "tenantId": app.Tenant, "conversationType": "channel", "isGroup": true},
			})
		}
	}
	presses := func(verb string) func(string) error {
		return func(string) error {
			runs, _ := split()
			if len(runs) == 0 {
				return errors.New("the channel is empty") //nolint:err113 // told once
			}
			last := runs[len(runs)-1]
			data, ok := dataOf(last.Body, verb)
			if !ok {
				return fmt.Errorf("no button %s in %s", verb, last.Body) //nolint:err113 // told once
			}
			return activity("invoke", object{
				"name": "adaptiveCard/action", "replyToId": last.ID,
				"value": object{"trigger": "manual", "action": object{"type": "Action.Execute", "verb": verb, "data": data}},
			})
		}
	}
	answered := func(private bool, text string) func() (bool, error) {
		return func() (bool, error) {
			_, all := split()
			return len(all) > 0 && (all[len(all)-1].Recipient != "") == private && contains(all[len(all)-1].Body, text), nil
		}
	}
	shows := func(n int, reply, want bool, parts ...string) func() (bool, error) {
		return func() (bool, error) {
			runs, _ := split()
			if len(runs) != n {
				return false, nil
			}
			last := runs[n-1]
			return last.Edits > 0 && (last.Root != "") == reply && contains(last.Body, parts...) == want, nil
		}
	}
	got := whole(t, "teams", map[string]any{"login_url": fake.URL, "metadata_url": fake.Metadata()}, func(base string) *person {
		p = &person{
			t: t, base: base,
			typed: map[string]string{"App Tenant ID": app.Tenant, "Microsoft App ID": app.ID, "Client secret": app.Secret},
			does: map[string]func(string) error{
				"set this Messaging endpoint": func(text string) error {
					path := regexp.MustCompile(`https://chat\.example\.com(/webhooks/teams/\w+)`).FindStringSubmatch(text)
					if path == nil {
						return errors.New("no endpoint") //nolint:err113 // told once
					}
					address = base + path[1]
					return nil
				},
				"The app package is this file": func(text string) error {
					z, err := zip.OpenReader(strings.TrimSpace(strings.Split(text, "\n")[2]))
					if err != nil {
						return err
					}
					_ = z.Close()
					team.Bots = []string{app.ID}
					fake.Team(team)
					return inTeam(object{"membersAdded": []object{bot}})
				},
				"@infraweave subscribe chat-check":   says("subscribe chat-check", false),
				"@infraweave unsubscribe chat-check": says("unsubscribe chat-check", false),
				"@infraweave help":                   says("help", true),
				"choose Show planned changes":        presses(showChanges),
				"choose Hide planned changes":        presses(hideChanges),
				"choose Confirm":                     presses(confirm),
				"choose Discard":                     presses(discard),
				"Remove the app from the team": func(string) error {
					team.Bots = nil
					fake.Team(team)
					return inTeam(object{"action": "remove"})
				},
			},
			sees: map[string]func() (bool, error){
				"Did Azure take the endpoint": func() (bool, error) { return address != "", nil },
				"not allowed to read":         answered(true, "not allowed to read"),
				`"Subscribed to chat-check"`:  answered(false, "Subscribed to chat-check"),
				"exactly one message":         shows(1, false, true, `"warning"`, confirm, discard),
				"terraform_data.check?":       shows(1, false, true, "terraform_data.check"),
				"Is the list gone again?":     shows(1, false, false, "terraform_data.check"),
				"not allowed to write":        func() (bool, error) { return contains(p.told, "not allowed to write"), nil },
				"now say FINISHED":            shows(1, false, true, "FINISHED"),
				"the list of commands":        answered(true, "subscribe"),
				"Two runs have started":       shows(3, true, true, `"warning"`, discard),
				"now say DISCARDED":           shows(3, true, true, "DISCARDED"),
			},
		}
		return p
	})
	if !strings.Contains(got, "14 passed, 0 failed, 1 not seen, 0 not run") || identifier.MatchString(got) {
		t.Errorf("the result names %q:\n%s", identifier.FindString(got), got)
	}
	if strings.Contains(p.said.String(), app.Secret) {
		t.Error("the secret was shown")
	}
}

// dataOf is the data of the button verb in a message.
func dataOf(body []byte, verb string) (object, bool) {
	var m struct {
		Attachments []struct {
			Content struct {
				Actions []struct {
					Verb string `json:"verb"`
					Data object `json:"data"`
				} `json:"actions"`
			} `json:"content"`
		} `json:"attachments"`
	}
	if json.Unmarshal(body, &m) != nil {
		return nil, false
	}
	for _, a := range m.Attachments {
		for _, action := range a.Content.Actions {
			if action.Verb == verb {
				return action.Data, true
			}
		}
	}
	return nil, false
}
