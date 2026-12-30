package chatlive

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestUnitARunReadsItsServiceThroughTheRelay(t *testing.T) {
	r := chi.NewRouter()
	answer := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) }
	}
	r.Get(WorkspacePath, answer(`{"id":"T1","name":"Team"}`))
	r.Get(MessagesPath, answer(`[{"id":"1","thread":"","edited":true,"body":{"text":"a"}}]`))
	r.Get(AnswersPath, answer(`[{"path":"/answers/1","body":{"text":"b"}}]`))
	s := httptest.NewServer(r)
	defer s.Close()
	relay := New(s.URL)
	if w, err := relay.Workspace(t.Context()); err != nil || w != (Workspace{ID: "T1", Name: "Team"}) {
		t.Errorf("Workspace = %+v, %v", w, err)
	}
	if m, err := relay.Messages(t.Context()); err != nil || len(m) != 1 || m[0].ID != "1" || !m[0].Edited || string(m[0].Body) != `{"text":"a"}` {
		t.Errorf("Messages = %+v, %v", m, err)
	}
	if a, err := relay.Answers(t.Context()); err != nil || len(a) != 1 || a[0].Path != "/answers/1" || string(a[0].Body) != `{"text":"b"}` {
		t.Errorf("Answers = %+v, %v", a, err)
	}
	if got := relay.AnswerURL("1"); got != s.URL+"/answers/1" {
		t.Errorf("AnswerURL = %s", got)
	}
}

func TestUnitWhatTheRelayRefusesIsReportedAsItSaysIt(t *testing.T) {
	r := chi.NewRouter()
	r.Get(MessagesPath, func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "Slack answered not_in_channel to conversations.history", http.StatusBadGateway)
	})
	r.Get(AnswersPath, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{")) })
	s := httptest.NewServer(r)
	relay := New(s.URL)
	const want = "read the chat service through the relay: 502 Slack answered not_in_channel to conversations.history"
	if _, err := relay.Messages(t.Context()); !errors.Is(err, ErrRelay) || err.Error() != want {
		t.Errorf("Messages = %v, want %s", err, want)
	}
	if _, err := relay.Answers(t.Context()); !errors.Is(err, ErrRelay) {
		t.Errorf("an answer that is no JSON = %v", err)
	}
	s.Close()
	if _, err := relay.Workspace(t.Context()); !errors.Is(err, ErrRelay) {
		t.Errorf("a relay that is gone = %v", err)
	}
	if _, err := New("://").Workspace(t.Context()); !errors.Is(err, ErrRelay) {
		t.Errorf("a relay without an address = %v", err)
	}
}

func TestUnitTheTestAppMayReadItsChannel(t *testing.T) {
	scopes := SlackScopes()
	if !slices.Contains(scopes, "channels:history") || !slices.Contains(scopes, "chat:write") {
		t.Errorf("the test's app asks for %v", scopes)
	}
}
