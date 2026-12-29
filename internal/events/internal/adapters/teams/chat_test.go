package teams_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/teams"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/runmessage"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/test/teamsapi"
)

// reached is the bot and the address that a channel is reached by.
type reached struct {
	address string
	gone    bool
	err     error
}

func (r reached) Reach(context.Context, kernel.AccountID, string) (joining.App, joining.Team, bool, error) {
	return bot(), joining.Team{ID: general, Address: r.address}, !r.gone, r.err
}

func (r reached) Read(context.Context, joining.Key) ([]joining.Channel, error) { return nil, r.err }

// keys derive a key from the data key id, of which active is in use and one that
// is gone answers fail.
type keys struct {
	active uint32
	gone   map[uint32]bool
	fail   error
}

func (k *keys) DeriveKey(purpose string) ([]byte, uint32, error) {
	key, err := k.DerivedKey(purpose, k.active)
	return key, k.active, errors.Join(err, k.fail)
}

func (k *keys) DerivedKey(purpose string, id uint32) ([]byte, error) {
	if k.gone[id] {
		return nil, errDown
	}
	return []byte(fmt.Sprintf("the key %d for %s", id, purpose)), nil
}

func chat(t *testing.T) (*teamsapi.Server, *teams.Chat) {
	t.Helper()
	s := microsoft(t)
	platform(s)
	return s, teams.NewChat(teams.New(hosts(s), nil), reached{address: s.ServiceURL()}, &keys{})
}

func latest(t *testing.T, s *teamsapi.Server) teamsapi.Message {
	t.Helper()
	all := s.Messages(deploys)
	if len(all) == 0 {
		t.Fatal("nothing was posted")
	}
	return all[len(all)-1]
}

// same compares JSON documents, so that a failure shows the layout.
func same(t *testing.T, got json.RawMessage, want string) {
	t.Helper()
	var a, b any
	if err := errors.Join(json.Unmarshal(got, &a), json.Unmarshal([]byte(want), &b)); err != nil {
		t.Fatal(err)
	}
	x, _ := json.MarshalIndent(a, "", " ") //nolint:errchkjson // it was decoded from JSON
	y, _ := json.MarshalIndent(b, "", " ") //nolint:errchkjson // as above
	if string(x) != string(y) {
		t.Errorf("sent\n%s\nwant\n%s", x, y)
	}
}

func refusedBy(t *testing.T, err error) *port.ChatError {
	t.Helper()
	refused, ok := errors.AsType[*port.ChatError](err)
	if !ok {
		t.Fatalf("%v is no refusal", err)
	}
	return refused
}

func TestUnitARunsMessageIsACard(t *testing.T) {
	s, c := chat(t)
	s.Member("ada-id", json.RawMessage(`{"id":"29:ada","name":"Ada *Lovelace*"}`))
	run := kernel.NewULID()
	to := posting.Destination{Channel: deploys}
	m := runmessage.Message{
		Run: run, Title: "Tracked change triggered by <at>Everyone</at>", Colour: runmessage.Yellow, State: "UNCONFIRMED", Decide: true, Planned: runmessage.Shown,
		Commit:    runmessage.Link{Text: "Fix [this](https://evil.example)", URL: "https://iw.example.com/run/1"},
		Stack:     runmessage.Link{Text: "Network", URL: "https://iw.example.com/stack/n"},
		Delta:     "3 to add, 0 to change, 0 to destroy",
		Resources: runmessage.Resources{Summary: "Resources +3", Lines: []string{"+ a.b", "+ c[\"**x**\"]"}, More: 1},
	}
	id, err := c.Post(t.Context(), to, posting.Content{Run: &m, Mentions: posting.Mentions{Users: []string{"ada-id", "gone@example"}}})
	if err != nil || id == "" {
		t.Fatal(id, err)
	}
	proof := buttons(t, latest(t, s).Body)[0].Data["proof"]
	if !c.Genuine(kernel.AccountID{}, run, proof) {
		t.Errorf("the proof %q of a button is not genuine", proof)
	}
	same(
		t,
		latest(t, s).Body,
		`{"type":"message","summary":"Tracked change triggered by <at>Everyone</at>","attachments":[{"contentType":"application/vnd.microsoft.card.adaptive","content":{
		"type":"AdaptiveCard","$schema":"http://adaptivecards.io/schemas/adaptive-card.json","version":"1.5",
		"msteams":{"width":"Full","entities":[{"type":"mention","text":"<at>Ada Lovelace</at>","mentioned":{"id":"ada-id","name":"Ada Lovelace"}}]},
		"body":[
			{"type":"TextBlock","wrap":true,"text":"<at>Ada Lovelace</at> gone@example"},
			{"type":"Container","style":"warning","items":[
				{"type":"RichTextBlock","inlines":[{"type":"TextRun","text":"Tracked change triggered by <at>\u200bEveryone</at>","weight":"Bolder"}]},
				{"type":"RichTextBlock","spacing":"None","inlines":[{"type":"TextRun","text":"Fix [this]\u200b(https://evil.example)","selectAction":{"type":"Action.OpenUrl","url":"https://iw.example.com/run/1"}}]}]},
			{"type":"RichTextBlock","inlines":[{"type":"TextRun","text":"Current state: ","weight":"Bolder"},{"type":"TextRun","text":"UNCONFIRMED"}]},
			{"type":"RichTextBlock","inlines":[{"type":"TextRun","text":"Delta: ","weight":"Bolder"},{"type":"TextRun","text":"3 to add, 0 to change, 0 to destroy"}]},
			{"type":"RichTextBlock","inlines":[{"type":"TextRun","text":"Stack: ","weight":"Bolder"},{"type":"TextRun","text":"Network","selectAction":{"type":"Action.OpenUrl","url":"https://iw.example.com/stack/n"}}]},
			{"type":"RichTextBlock","inlines":[{"type":"TextRun","text":"Resources +3","weight":"Bolder"}]},
			{"type":"RichTextBlock","spacing":"None","inlines":[{"type":"TextRun","text":"+ a.b","fontType":"Monospace"}]},
			{"type":"RichTextBlock","spacing":"None","inlines":[{"type":"TextRun","text":"+ c[\"**x**\"]","fontType":"Monospace"}]},
			{"type":"RichTextBlock","inlines":[{"type":"TextRun","text":"and 1 more"}]}],
		"actions":[
			{"type":"Action.Execute","title":"Confirm","verb":"run.confirm","style":"positive","data":{"run":"`+run.String()+`","proof":"`+proof+`"}},
			{"type":"Action.Execute","title":"Discard","verb":"run.discard","style":"destructive","data":{"run":"`+run.String()+`","proof":"`+proof+`"}},
			{"type":"Action.Execute","title":"Hide planned changes","verb":"run.hide_changes","data":{"run":"`+run.String()+`","proof":"`+proof+`"}}]}}]}`,
	)

	for colour, style := range map[runmessage.Colour]string{runmessage.Blue: "accent", runmessage.Red: "attention", "": "default"} {
		m = runmessage.Message{Run: run, Title: "Module test", Colour: colour, State: "FAILED", IsModule: true, Commit: m.Commit, Stack: m.Stack}
		if err := c.Edit(t.Context(), to, id, posting.Content{Run: &m}); err != nil {
			t.Fatal(err)
		}
		got := string(latest(t, s).Body)
		if !strings.Contains(got, `"style":"`+style+`"`) || !strings.Contains(got, `"Module: "`) || strings.Contains(got, "actions") ||
			strings.Contains(got, "TextBlock\",\"wrap") {
			t.Errorf("the edit to %q is %s", colour, got)
		}
	}
	if all := s.Messages(deploys); len(all) != 1 || all[0].Edits != 3 || all[0].ID != id {
		t.Errorf("the channel holds %+v", all)
	}
}

func TestUnitATeamsTextIsSentAsWrittenOrPlain(t *testing.T) {
	s, c := chat(t)
	s.Member("ada-id", json.RawMessage(`{"id":"29:ada","name":"Ada"}`))
	to := posting.Destination{Channel: deploys, Thread: "1700"}
	if _, err := c.Post(t.Context(), to, posting.Content{Text: "**Look** [here](https://iw.example.com)", Written: true}); err != nil {
		t.Fatal(err)
	}
	same(t, latest(t, s).Body, `{"type":"message","textFormat":"extendedmarkdown","text":"**Look** [here](https://iw.example.com)"}`)
	if got := latest(t, s).Root; got != "1700" {
		t.Errorf("the reply is to %q", got)
	}
	if _, err := c.Post(t.Context(), to, posting.Content{Text: "failed:\n\n<at>Ada</at>", Mentions: posting.Mentions{Users: []string{"ada-id"}}}); err != nil {
		t.Fatal(err)
	}
	same(t, latest(t, s).Body, `{"type":"message","summary":"failed:","attachments":[{"contentType":"application/vnd.microsoft.card.adaptive","content":{
		"type":"AdaptiveCard","$schema":"http://adaptivecards.io/schemas/adaptive-card.json","version":"1.5",
		"msteams":{"width":"Full","entities":[{"type":"mention","text":"<at>Ada</at>","mentioned":{"id":"ada-id","name":"Ada"}}]},
		"body":[
			{"type":"TextBlock","wrap":true,"text":"<at>Ada</at>"},
			{"type":"RichTextBlock","inlines":[{"type":"TextRun","text":"failed:"}]},
			{"type":"RichTextBlock","inlines":[{"type":"TextRun","text":"<at>\u200bAda</at>"}]}]}}]}`)
}

func size(raw json.RawMessage) int { return 2 * len(utf16.Encode([]rune(string(raw)))) }

func TestUnitAMessageOverTheLimitIsShortened(t *testing.T) {
	s, c := chat(t)
	to := posting.Destination{Channel: deploys}
	m := runmessage.Message{Planned: runmessage.Shown, Resources: runmessage.Resources{Summary: "Resources +30", More: 5}}
	for range 30 {
		m.Resources.Lines = append(m.Resources.Lines, "+ "+strings.Repeat("ü", 2000))
	}
	if _, err := c.Post(t.Context(), to, posting.Content{Run: &m}); err != nil {
		t.Fatal(err)
	}
	body := latest(t, s).Body
	if shown := strings.Count(string(body), "+ üü"); size(body) > 80<<10 || shown < 10 || !strings.Contains(string(body), fmt.Sprintf("and %d more", 35-shown)) {
		t.Errorf("%d bytes show %d resources: %.200s", size(body), shown, body[len(body)-200:])
	}
	for _, content := range []posting.Content{
		{Text: strings.Repeat("&#42;𝕏", 20_000), Written: true},
		{Text: strings.Repeat("line\n", 20_000)},
		{Text: strings.Repeat("𝕏", 60_000)},
	} {
		if _, err := c.Post(t.Context(), to, content); err != nil {
			t.Fatal(err)
		}
		if body := latest(t, s).Body; size(body) > 80<<10 || size(body) < 20<<10 || !strings.Contains(string(body), "…") || strings.Contains(string(body), "\ufffd") {
			t.Errorf("a long text is sent in %d bytes, ending in %s", size(body), body[len(body)-60:])
		}
	}
}

func TestUnitAnEscapedValueIsPlainTextInTeams(t *testing.T) {
	_, c := chat(t)
	for value, want := range map[string]string{
		"<at>Ada</at> & <b>x</b>":     "&lt;at&gt;Ada&lt;/at&gt; &amp; &lt;b&gt;x&lt;/b&gt;",
		"[x](https://evil.example)":   "&#91;x&#93;&#40;https://evil.example&#41;",
		"**b** _i_ ~s~ `c` $m$ a|b #": "&#42;&#42;b&#42;&#42; &#95;i&#95; &#126;s&#126; &#96;c&#96; &#36;m&#36; a&#124;b &#35;",
		"one\n- two\n  3. three":      "one\n&#45; two\n&#32; 3. three",
		"- list":                      "&#45; list",
		"12. x\n=== \\":               "&#49;2. x\n&#61;== &#92;",
		"network-prod":                "network-prod",
	} {
		if got := c.Escape(value); got != want {
			t.Errorf("%q is escaped to %q, want %q", value, got, want)
		}
	}
}

func TestUnitTeamsRefusalOfAMessage(t *testing.T) {
	s, c := chat(t)
	to, content := posting.Destination{Channel: deploys}, posting.Content{Text: "x"}
	for status, wait := range map[int]string{429: "7", 412: "", 502: "", 504: ""} {
		s.Fail(teamsapi.Post, teamsapi.Failure{Status: status, RetryAfter: wait, Code: "Passing", Message: "Later."})
		_, err := c.Post(t.Context(), to, content)
		if got := refusedBy(t, err); !got.Later || got.Code != "Passing" || (got.After == 7*time.Second) != (wait != "") {
			t.Errorf("%d: %+v", status, got)
		}
	}
	s.Team(teamsapi.Team{Tenant: tenant, ID: general, Channels: []teamsapi.Place{{ID: deploys}}})
	_, err := c.Post(t.Context(), to, content)
	if got := refusedBy(
		t,
		err,
	); got.Later ||
		!reflect.DeepEqual(
			*got,
			port.ChatError{System: "Microsoft", Call: "a message", Code: "BotNotInConversationRoster", Detail: "The bot is not part of the conversation roster."},
		) {
		t.Errorf("a bot that was removed: %+v", got)
	}
	platform(s)
	if err := c.Edit(t.Context(), to, "404", content); !errors.Is(err, posting.ErrDeleted) {
		t.Errorf("a deleted message: %v", err)
	}
	s.Fail(teamsapi.Edit, teamsapi.Failure{Status: http.StatusNotFound, Code: "ConversationNotFound"})
	if got := refusedBy(t, c.Edit(t.Context(), to, "404", content)); got.Code != "ConversationNotFound" || got.Later {
		t.Errorf("a deleted channel: %+v", got)
	}
	s.Fail(teamsapi.Member, teamsapi.Failure{Status: http.StatusTooManyRequests, Code: "TooManyRequests"})
	content.Mentions.Users = []string{"ada-id"}
	_, err = c.Post(t.Context(), to, content)
	if got := refusedBy(t, err); !got.Later {
		t.Errorf("a person who can't be read now: %+v", got)
	}
	for _, tc := range []struct {
		of   reached
		want error
	}{{reached{gone: true}, posting.ErrNoChannel}, {reached{err: context.Canceled}, context.Canceled}} {
		if _, err := teams.NewChat(teams.New(hosts(s), nil), tc.of, &keys{}).Post(t.Context(), to, posting.Content{}); !errors.Is(err, tc.want) {
			t.Errorf("%+v: %v", tc.of, err)
		}
	}
}
