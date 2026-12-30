package slackapi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

var theBot = Bot{Token: "xoxb-installed", Team: "T1", TeamName: "Team", User: "U0BOT", ID: "B1", Scopes: []string{"channels:read", "chat:write"}}

// as asks method with form as the holder of token, and returns the answer and
// its scopes header.
func as(t *testing.T, s *Server, token, method string, form url.Values) (map[string]any, string) {
	t.Helper()
	r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, s.URL+"/api/"+method, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Content-Type", Form)
	r.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s answered %s: %v", method, raw, err)
	}
	return out, resp.Header.Get("X-OAuth-Scopes")
}

func TestUnitAnInstalledBotSaysWhoItIsAndEveryOtherTokenIsRefused(t *testing.T) {
	s := start(t)
	s.Install(theBot)
	got, scopes := as(t, s, theBot.Token, "auth.test", nil)
	if got["ok"] != true || got["team_id"] != "T1" || got["team"] != "Team" || got["user_id"] != "U0BOT" || got["bot_id"] != "B1" || scopes != "channels:read,chat:write" {
		t.Errorf("auth.test = %v with the scopes %q", got, scopes)
	}
	for _, method := range []string{"auth.test", "chat.postMessage", "conversations.history"} {
		if got, _ := as(t, s, "xoxb-another", method, nil); got["error"] != "invalid_auth" {
			t.Errorf("%s with another token = %v", method, got)
		}
	}
}

func post(t *testing.T, s *Server, token, body string) {
	t.Helper()
	if got := call(t, s, "chat.postMessage", body, func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+token) }); got != "" {
		t.Fatalf("chat.postMessage answers %q", got)
	}
}

// list pages through method's messages one at a time.
func list(t *testing.T, s *Server, method string, form url.Values) []map[string]any {
	t.Helper()
	form.Set("limit", "1")
	var out []map[string]any
	for {
		got, _ := as(t, s, theBot.Token, method, form)
		if got["ok"] != true {
			t.Fatalf("%s = %v", method, got)
		}
		for _, m := range got["messages"].([]any) {
			out = append(out, m.(map[string]any))
		}
		if got["has_more"] != true {
			return out
		}
		form.Set("cursor", got["response_metadata"].(map[string]any)["next_cursor"].(string))
	}
}

func TestUnitAChannelIsReadAsSlackShowsIt(t *testing.T) {
	s := start(t)
	s.Install(theBot)
	s.Channel("C1", "deploys")
	s.Say("C1", "U1", "hello")
	post(
		t,
		s,
		theBot.Token,
		`{"channel":"C1","text":"first","attachments":[{"color":"#ECB22E","fallback":"f","blocks":[{"type":"actions","elements":[{"action_id":"a","value":"v"}]}]}]}`,
	)
	first := s.Messages("C1")[1].Timestamp
	post(t, s, theBot.Token, `{"channel":"C1","text":"reply","thread_ts":"`+first+`"}`)
	if got := call(
		t,
		s,
		"chat.update",
		`{"channel":"C1","ts":"`+first+`","text":"edited"}`,
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer "+theBot.Token) },
	); got != "" {
		t.Fatal(got)
	}

	all := list(t, s, "conversations.history", url.Values{"channel": {"C1"}})
	if len(all) != 2 || all[0]["text"] != "edited" || all[0]["reply_count"] != float64(1) || all[0]["thread_ts"] != first || all[0]["bot_id"] != "B1" || all[0]["edited"] == nil ||
		all[1]["text"] != "hello" || all[1]["user"] != "U1" || all[1]["bot_id"] != nil {
		t.Errorf("the history, newest first, is %v", all)
	}
	thread := list(t, s, "conversations.replies", url.Values{"channel": {"C1"}, "ts": {first}})
	if len(thread) != 2 || thread[0]["text"] != "edited" || thread[1]["text"] != "reply" || thread[1]["thread_ts"] != first {
		t.Errorf("the thread, its first message first, is %v", thread)
	}
	post(t, s, theBot.Token, `{"channel":"C1","text":"card","attachments":[{"color":"#ECB22E","fallback":"f"}]}`)
	all = list(t, s, "conversations.history", url.Values{"channel": {"C1"}})
	if raw, _ := json.Marshal(all[0]["attachments"]); !strings.Contains(string(raw), `"color":"ECB22E"`) {
		t.Errorf("the colour is read back as %s", raw)
	}
	for form, want := range map[string]string{"channel=C2": "channel_not_found", "channel=C1&ts=1": "thread_not_found"} {
		values, _ := url.ParseQuery(form)
		if got, _ := as(t, s, theBot.Token, "conversations.replies", values); got["error"] != want {
			t.Errorf("the replies of %s = %v, want %s", form, got, want)
		}
	}
	if got, _ := as(t, s, theBot.Token, "conversations.info", url.Values{"channel": {"C1"}}); got["channel"].(map[string]any)["is_member"] != true {
		t.Errorf("the channel is %v", got)
	}
	s.Leave("C1")
	if got, _ := as(t, s, theBot.Token, "conversations.info", url.Values{"channel": {"C1"}}); got["channel"].(map[string]any)["is_member"] != false {
		t.Errorf("the channel the bot left is %v", got)
	}
	if got, _ := as(t, s, theBot.Token, "conversations.history", url.Values{"channel": {"C1"}}); got["error"] != "not_in_channel" {
		t.Errorf("the history of a channel the bot left = %v", got)
	}
}

// A message whose thread has replies stays as Slack's own note until the
// last reply is deleted too.
func TestUnitABotDeletesItsOwnMessagesAlone(t *testing.T) {
	s := start(t)
	s.Install(theBot)
	s.Channel("C1", "deploys")
	s.Say("C1", "U1", "hello")
	post(t, s, theBot.Token, `{"channel":"C1","text":"first"}`)
	other, first := s.Messages("C1")[0].Timestamp, s.Messages("C1")[1].Timestamp
	post(t, s, theBot.Token, `{"channel":"C1","text":"reply","thread_ts":"`+first+`"}`)
	reply := s.Messages("C1")[2].Timestamp
	for _, c := range []struct{ ts, want string }{
		{other, "cant_delete_message"},
		{"1", "message_not_found"},
		{first, ""},
		{first, "cant_delete_message"},
	} {
		got, _ := as(t, s, theBot.Token, "chat.delete", url.Values{"channel": {"C1"}, "ts": {c.ts}})
		if code, _ := got["error"].(string); code != c.want {
			t.Errorf("chat.delete of %s = %v, want %q", c.ts, got, c.want)
		}
	}
	if all := list(t, s, "conversations.history", url.Values{"channel": {"C1"}}); len(all) != 2 || all[0]["subtype"] != "tombstone" {
		t.Errorf("a deleted message with a reply is %v", all)
	}
	if got, _ := as(t, s, theBot.Token, "chat.delete", url.Values{"channel": {"C1"}, "ts": {reply}}); got["ok"] != true {
		t.Errorf("chat.delete of the reply = %v", got)
	}
	left := s.Messages("C1")
	if texts := slices.Collect(func(yield func(string) bool) {
		for _, m := range left {
			if !yield(string(m.Body)) {
				return
			}
		}
	}); len(left) != 1 || !strings.Contains(texts[0], "hello") {
		t.Errorf("the channel still has %v", texts)
	}
}
