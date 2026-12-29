package teams_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/teams"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/chatting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/runmessage"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/test/teamsapi"
)

type button struct {
	Verb string            `json:"verb"`
	Data map[string]string `json:"data"`
}

func buttons(t *testing.T, body json.RawMessage) []button {
	t.Helper()
	var m struct {
		Attachments []struct {
			Content struct {
				Actions []button `json:"actions"`
			} `json:"content"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(body, &m); err != nil || len(m.Attachments) != 1 || len(m.Attachments[0].Content.Actions) == 0 {
		t.Fatalf("no buttons in %s, %v", body, err)
	}
	return m.Attachments[0].Content.Actions
}

func pressing(s *teamsapi.Server, changes object) object {
	a := said(s, "")
	delete(a, "entities")
	delete(a, "text")
	a["type"], a["name"], a["id"], a["replyToId"] = "invoke", "adaptiveCard/action", "f:1", "1800000000009"
	a["value"] = object{"trigger": "manual", "action": object{"type": "Action.Execute", "verb": "run.confirm", "data": object{
		"run": "the run", "proof": "the proof", "user": "29:somebody", "account": "another", "channel": "19:another",
	}}}
	for name, value := range changes {
		a[name] = value
	}
	return a
}

func TestUnitACommandIsReadWithoutTheMention(t *testing.T) {
	s := microsoft(t)
	platform(s)
	for text, want := range map[string]struct {
		verb    chatting.Verb
		subject string
	}{
		"<at>infraweave</at> subscribe infra":                                         {chatting.Subscribe, "infra"},
		"  <at>infraweave</at>&nbsp;  Trigger \n\n infra  ":                           {chatting.Trigger, "infra"},
		"<p><strong><at>infraweave</at></strong> unsubscribe&nbsp;<em>infra</em></p>": {chatting.Unsubscribe, "infra"},
		"<at>infraweave</at> **trigger** `infra`":                                     {chatting.Trigger, "infra"},
		"subscribe infra <at>infraweave</at>":                                         {chatting.Subscribe, "infra"},
		"<at id=\"0\">infraweave</at> subscribe infra":                                {chatting.Subscribe, "infra"},
		"<at>infraweave</at>":                                                         {chatting.Help, ""},
		"<at>infraweave</at> trigger infra please":                                    {chatting.Help, ""},
		"<at>infraweave</at> <at>infraweave</at> trigger infra_net":                   {chatting.Trigger, "infra_net"},
	} {
		a := &apps{}
		m := said(s, "")
		m["text"] = text
		if w := received(t, s, a, "default", teamsapi.Token{}, m); w.Code != http.StatusOK || w.Body.Len() != 0 {
			t.Errorf("%q is answered %d %q", text, w.Code, w.Body)
		}
		if len(a.asked) != 1 || a.asked[0].Verb != want.verb || a.asked[0].Subject != want.subject {
			t.Errorf("%q asks for %+v", text, a.asked)
			continue
		}
		command := "@infraweave"
		if want.verb != chatting.Help {
			command += " " + a.asked[0].Chat.Command[len("@infraweave "):len("@infraweave ")+len(want.verb)] + " " + want.subject
		}
		if r := a.asked[0].Chat; r.Command != command || r.System != accessapi.MicrosoftTeams || r.Team.ID != general || r.Channel.ID != deploys ||
			r.User != (accessapi.ChatUser{ID: entra, DisplayName: "Ada"}) {
			t.Errorf("%q is asked as %+v", text, r)
		}
	}
	if all := s.Messages(deploys); len(all) != 0 {
		t.Errorf("the bot wrote %+v", all)
	}
}

func TestUnitOnlyAConnectedTeamsCommandIsDone(t *testing.T) {
	s := microsoft(t)
	platform(s)
	s.Member("29:person", json.RawMessage(`{}`))
	a := &apps{says: "how to connect"}
	received(t, s, a, "default", teamsapi.Token{}, said(s, "trigger infra"))
	if len(a.asked) != 0 {
		t.Errorf("asked %+v", a.asked)
	}
	a = &apps{told: "the help"}
	received(t, s, a, "default", teamsapi.Token{}, said(s, "help"))
	all := s.Messages(deploys)
	if len(all) != 2 || all[1].Recipient != "29:person" || all[1].Root != "1799999999999" || !strings.Contains(string(all[1].Body), "the help") {
		t.Errorf("the bot wrote %+v", all)
	}
	nobody := said(s, "trigger infra")
	nobody["from"] = object{"id": "29:person", "name": "Ada"}
	a = &apps{}
	if w := received(t, s, a, "default", teamsapi.Token{}, nobody); w.Code != http.StatusBadRequest || len(a.asked) != 0 {
		t.Errorf("a command of nobody is answered %d", w.Code)
	}
}

func TestUnitAPressIsAskedAsTheRequestSaysAndAnsweredWithTheCard(t *testing.T) {
	s := microsoft(t)
	platform(s)
	run := kernel.NewULID()
	a := &apps{pressed: chatting.Pressed{Run: run}}
	w := received(t, s, a, "default", teamsapi.Token{}, pressing(s, nil))
	if len(a.asked) != 1 {
		t.Fatalf("asked %+v", a.asked)
	}
	r := a.asked[0]
	if r.Verb != chatting.Confirm || r.Subject != "the run" || r.Proof != "the proof" || r.Message != "1800000000009" || r.Chat.Command != "run.confirm" ||
		r.Chat.User.ID != entra || r.Chat.Channel.ID != deploys || r.Chat.Team.ID != general || r.Chat.System != accessapi.MicrosoftTeams {
		t.Errorf("asked %+v", r)
	}
	var got struct {
		Status int    `json:"statusCode"`
		Type   string `json:"type"`
		Value  struct {
			Type    string   `json:"type"`
			Actions []button `json:"actions"`
		} `json:"value"`
	}
	if err := json.Unmarshal(
		w.Body.Bytes(),
		&got,
	); err != nil || w.Code != http.StatusOK || got.Status != http.StatusOK || w.Header().Get("Content-Type") != "application/json; charset=utf-8" ||
		got.Type != "application/vnd.microsoft.card.adaptive" || got.Value.Type != "AdaptiveCard" ||
		got.Value.Actions[0].Data["run"] != run.String() ||
		!strings.Contains(w.Body.String(), "Seen in "+deploys) {
		t.Errorf("answered %d %s, %v", w.Code, w.Body, err)
	}
	for name, tc := range map[string]struct {
		a    *apps
		want string
	}{
		"a text":                   {&apps{pressed: chatting.Pressed{Answer: chatting.Answer{Text: "No."}}}, `{"statusCode":200,"type":"application/vnd.microsoft.activity.message","value":"No."}`},
		"a run that can't be read": {&apps{look: errDown}, `{"statusCode":200,"type":"application/vnd.microsoft.activity.message","value":"Done."}`},
	} {
		if w := received(t, s, tc.a, "default", teamsapi.Token{}, pressing(s, nil)); strings.TrimSpace(w.Body.String()) != tc.want {
			t.Errorf("%s: answered %s", name, w.Body)
		}
	}
	if all := s.Messages(deploys); len(all) != 0 {
		t.Errorf("the bot wrote %+v", all)
	}
}

func TestUnitAPressThatIsNoneIsRefused(t *testing.T) {
	s := microsoft(t)
	for name, tc := range map[string]struct {
		a      *apps
		change object
		want   int
	}{
		"data of another kind": {&apps{}, object{"value": object{"action": object{"data": object{"run": 1}}}}, http.StatusBadRequest},
		"nobody":               {&apps{}, object{"from": object{"id": "29:person"}}, http.StatusBadRequest},
		"a store that is away": {&apps{acts: errDown}, nil, http.StatusServiceUnavailable},
		"another request":      {&apps{}, object{"name": "task/fetch", "value": 1}, http.StatusOK},
		"another tenant's":     {&apps{}, object{"conversation": object{"id": deploys, "tenantId": elsewhere}}, http.StatusForbidden},
	} {
		if w := received(t, s, tc.a, "default", teamsapi.Token{}, pressing(s, tc.change)); w.Code != tc.want || w.Body.Len() != 0 || len(tc.a.asked) != 0 && tc.a.acts == nil {
			t.Errorf("%s: answered %d %s after %+v", name, w.Code, w.Body, tc.a.asked)
		}
	}
}

func TestUnitWhatIsSentAgainHasTheSameName(t *testing.T) {
	s := microsoft(t)
	a := &apps{pressed: chatting.Pressed{Answer: chatting.Answer{Text: "No."}}}
	for _, change := range []object{nil, {"timestamp": "2027-01-15T08:00:09Z"}, {"id": "f:2"}, {"id": ""}, {"id": "", "timestamp": "2027-01-15T08:00:09Z"}} {
		received(t, s, a, "default", teamsapi.Token{}, pressing(s, change))
	}
	seen := map[string]int{}
	for _, one := range a.digests {
		seen[one]++
	}
	if len(a.digests) != 5 || len(seen) != 4 || seen[a.digests[0]] != 2 {
		t.Errorf("the requests are named %v", a.digests)
	}
}

func TestUnitAProofIsForOneRunOfOneAccount(t *testing.T) {
	s := microsoft(t)
	platform(s)
	k := &keys{gone: map[uint32]bool{}}
	c := teams.NewChat(teams.New(hosts(s), nil), reached{address: s.ServiceURL()}, k)
	account, run := kernel.NewAccountID(), kernel.NewULID()
	to := posting.Destination{Account: account, Channel: deploys}
	content := posting.Content{Run: &runmessage.Message{Run: run, Title: "Run", Decide: true}}
	if _, err := c.Post(t.Context(), to, content); err != nil {
		t.Fatal(err)
	}
	proof := buttons(t, latest(t, s).Body)[0].Data["proof"]
	k.active = 1
	if !c.Genuine(account, run, proof) {
		t.Error("a button does not work after a rotation")
	}
	raw, err := base64.RawURLEncoding.DecodeString(proof)
	if err != nil {
		t.Fatal(err)
	}
	raw[len(raw)-1] ^= 1
	for name, ok := range map[string]bool{
		"another run":      c.Genuine(account, kernel.NewULID(), proof),
		"another account":  c.Genuine(kernel.NewAccountID(), run, proof),
		"no proof":         c.Genuine(account, run, ""),
		"a changed proof":  c.Genuine(account, run, base64.RawURLEncoding.EncodeToString(raw)),
		"a shorter proof":  c.Genuine(account, run, proof[:20]),
		"what is no proof": c.Genuine(account, run, "?"),
	} {
		if ok {
			t.Errorf("%s is genuine", name)
		}
	}
	k.gone[0] = true
	if c.Genuine(account, run, proof) {
		t.Error("a proof by a key that was destroyed is genuine")
	}
	k.fail = errDown
	if _, err := c.Post(t.Context(), to, content); !errors.Is(err, errDown) {
		t.Errorf("a message without a key = %v", err)
	}
}

// late is a channel that is known once the team was read again.
type late struct {
	reached
	read *int
	err  error
}

func (l late) Reach(ctx context.Context, a kernel.AccountID, channel string) (joining.App, joining.Team, bool, error) {
	app, team, _, err := l.reached.Reach(ctx, a, channel)
	return app, team, *l.read > 0, err
}

func (l late) Read(_ context.Context, key joining.Key) ([]joining.Channel, error) {
	if key.Team != general {
		return nil, errDown
	}
	*l.read++
	return nil, l.err
}

func from(channel string) accessapi.ChatRequest {
	return accessapi.ChatRequest{Team: accessapi.ChatPlace{ID: general}, Channel: accessapi.ChatPlace{ID: channel}, User: accessapi.ChatUser{ID: entra}}
}

func TestUnitWhoBelongsToTheTeamsTenant(t *testing.T) {
	s, c := chat(t)
	for name, tc := range map[string]struct {
		about object
		in    bool
		team  string
	}{
		"a member":                        {object{}, true, tenant},
		"a member without a stated role":  {object{"userRole": nil}, true, tenant},
		"somebody of another tenant":      {object{"tenantId": elsewhere}, false, elsewhere},
		"a guest by role":                 {object{"userRole": "guest"}, false, ""},
		"a guest by name":                 {object{"userPrincipalName": "eve_other#ext#@acme"}, false, ""},
		"somebody anonymous":              {object{"userRole": "anonymous", "tenantId": nil}, false, ""},
		"somebody without a stated name":  {object{"userPrincipalName": nil}, false, ""},
		"somebody of a tenant not stated": {object{"tenantId": nil}, false, ""},
	} {
		about := object{
			"id":                "29:person",
			"aadObjectId":       strings.ToUpper(entra),
			"name":              "Ada",
			"givenName":         "Ada",
			"surname":           "Lovelace",
			"userRole":          "user",
			"userPrincipalName": "ada",
			"tenantId":          tenant,
		}
		for key, value := range tc.about {
			about[key] = value
		}
		raw, _ := json.Marshal(about) //nolint:errchkjson // strings always encode
		s.Member(entra, raw)
		got, err := c.Person(t.Context(), from(deploys))
		if want := (accessapi.ChatUser{ID: entra, DisplayName: "Ada", RealName: "Ada Lovelace", Team: tc.team, InTeam: tc.in}); err != nil || got != want {
			t.Errorf("%s is %+v, %v, want %+v", name, got, err, want)
		}
	}
	s.Member(entra, json.RawMessage(`{"aadObjectId":"`+elsewhere+`"}`))
	if _, err := c.Person(t.Context(), from(deploys)); err == nil {
		t.Error("another person is taken for the one who asked")
	}
	if got, err := c.Channel(t.Context(), from(deploys)); err != nil || got != (posting.Channel{ID: deploys}) {
		t.Errorf("the channel is %+v, %v", got, err)
	}
}

func TestUnitAPersonIsLookedUpInTheirChannel(t *testing.T) {
	s := microsoft(t)
	platform(s)
	s.Member(entra, json.RawMessage(`{"aadObjectId":"`+entra+`","tenantId":"`+tenant+`","userPrincipalName":"ada"}`))
	at := reached{address: s.ServiceURL()}
	of := func(c teams.Connections) *teams.Chat { return teams.NewChat(teams.New(hosts(s), nil), c, &keys{}) }
	read := 0
	if got, err := of(late{reached: at, read: &read}).Person(t.Context(), from(deploys)); err != nil || !got.InTeam || read != 1 {
		t.Errorf("in a new channel the person is %+v, %v after %d reads", got, err, read)
	}
	read = 0
	if _, err := of(late{reached: at, read: &read, err: errDown}).Person(t.Context(), from(deploys)); !errors.Is(err, errDown) {
		t.Errorf("a team that can't be read = %v", err)
	}
	gone := of(reached{address: s.ServiceURL(), gone: true})
	if _, err := gone.Person(t.Context(), from(deploys)); !errors.Is(err, chatting.ErrNoChannel) {
		t.Errorf("a channel nobody has = %v", err)
	}
	if _, err := gone.Channel(t.Context(), from(deploys)); !errors.Is(err, chatting.ErrNoChannel) {
		t.Errorf("a channel nobody has = %v", err)
	}
	if err := gone.Answer(t.Context(), kernel.AccountID{}, `{"channel":"`+deploys+`"}`, chatting.Answer{Text: "Hello"}); !errors.Is(err, posting.ErrNoChannel) {
		t.Errorf("an answer in it = %v", err)
	}
	if _, err := of(at).Person(t.Context(), from("19:private")); !errors.Is(err, chatting.ErrNoChannel) {
		t.Errorf("a channel the bot is not in = %v", err)
	}
	stranger := from(deploys)
	stranger.User.ID = elsewhere
	if _, err := of(at).Person(t.Context(), stranger); refusedBy(t, err).Code != "MemberNotFoundInConversation" {
		t.Errorf("somebody who left = %v", err)
	}
}

func TestUnitAnAnswerIsPrivateWhereTeamsSupportsIt(t *testing.T) {
	s, c := chat(t)
	s.Member("29:person", json.RawMessage(`{}`))
	where := func(person string) string {
		return `{"channel":"` + deploys + `","root":"1799999999999","person":"` + person + `"}`
	}
	for i, tc := range []struct {
		person    string
		answer    chatting.Answer
		recipient string
	}{
		{"29:person", chatting.Answer{Text: "No."}, "29:person"},
		{"29:person", chatting.Answer{Text: "Subscribed", Public: true}, ""},
		{"29:unsupported", chatting.Answer{Text: "No."}, ""},
		{"", chatting.Answer{Text: "No."}, ""},
	} {
		if err := c.Answer(t.Context(), kernel.AccountID{}, where(tc.person), tc.answer); err != nil {
			t.Fatal(err)
		}
		if got := latest(
			t,
			s,
		); len(s.Messages(deploys)) != i+1 || got.Recipient != tc.recipient || got.Root != "1799999999999" ||
			!strings.Contains(string(got.Body), tc.answer.Text) {
			t.Errorf("answer %d is %+v", i, got)
		}
	}
	s.Fail(teamsapi.Private, teamsapi.Failure{Status: http.StatusTooManyRequests, Code: "Throttled", RetryAfter: "3"})
	if err := c.Answer(t.Context(), kernel.AccountID{}, where("29:person"), chatting.Answer{Text: "No."}); !refusedBy(t, err).Later || len(s.Messages(deploys)) != 4 {
		t.Errorf("a limit = %v", err)
	}
	if err := c.Answer(t.Context(), kernel.AccountID{}, "nowhere", chatting.Answer{Text: "No."}); err == nil {
		t.Error("an answer goes nowhere")
	}
}
