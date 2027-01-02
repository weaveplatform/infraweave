package sdk

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/pkg/client/api"
)

// scripted answers each request with the next of answers, and keeps what it
// was asked to go on after.
type scripted struct {
	answers []func(http.ResponseWriter)
	after   []string
	paths   []string
}

func (s *scripted) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.after = append(s.after, r.Header.Get("Last-Event-ID"))
	s.paths = append(s.paths, r.URL.RequestURI())
	next := s.answers[0]
	if len(s.answers) > 1 {
		s.answers = s.answers[1:]
	}
	next(w)
}

func events(body string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(body))
	}
}

func refusal(status int, slug string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `{"type":%q,"title":"Refused","status":%d}`, TypePrefix+slug, status)
	}
}

func streaming(t *testing.T, s *scripted) *Client {
	t.Helper()
	c, err := New("http://example.test", WithToken("t"), WithRetry(Retry{Attempts: 2, MaxWait: time.Minute}), WithHTTPClient(inMemory{s}))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// read collects a stream as "<id> <type>".
func read(stream iter.Seq2[Message, error]) (got []string, err error) {
	for m, failed := range stream {
		if failed != nil {
			return got, failed
		}
		got = append(got, m.ID+" "+m.Type)
	}
	return got, nil
}

// TestUnitStreamGoesOn checks that a stream yields its messages across dropped
// connections, a stopping server and one that is briefly away, each time
// after the last whole block, waiting as the server asks, until the log is
// complete.
func TestUnitStreamGoesOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &scripted{answers: []func(http.ResponseWriter){
			events("retry: 5000\n\n: \n\nid: 1\nevent: state\ndata: {\"state\":\"QUEUED\",\"stateVersion\":1,\"timestamp\":7}\n\nid: 2\nevent: log\nda"),
			events("retry: 1000\r\nid: 3\r\n\r\nevent: end\ndata: {\"reason\":\"shutdown\"}\n\n"),
			refusal(http.StatusServiceUnavailable, "service-unavailable"),
			events(
				"id: 4\nevent: log\ndata: {\"state\":\"QUEUED\",\"messages\":[{\"message\":\"hi\",\"timestamp\":8}]}\n\nid: 5\nevent: later\ndata: {}\n\nevent: end\ndata: {\"reason\":\"finished\"}\n\n",
			),
		}}
		start := time.Now()
		var messages []Message
		for m, err := range streaming(t, s).RunLogsStream(t.Context(), "R", true, "") {
			if err != nil {
				t.Fatal(err)
			}
			messages = append(messages, m)
		}
		if len(messages) != 3 || messages[0].Data.(api.RunStateEntered).State != "QUEUED" || messages[1].Data.(api.RunLogLines).Messages[0].Message != "hi" ||
			messages[2].Type != "later" {
			t.Errorf("yielded %+v", messages)
		}
		if want := []string{"", "1", "3", "3"}; !slices.Equal(s.after, want) {
			t.Errorf("went on after %q, want %q", s.after, want)
		}
		if took := time.Since(start); took != 7*time.Second {
			t.Errorf("waited %s, want 7s", took)
		}
		if s.paths[0] != "/api/v1/runs/R/logs/stream?sanitize=true" {
			t.Errorf("asked %s", s.paths[0])
		}
	})
}

// TestUnitStreamsAreAsked checks the path and the place each stream asks for,
// and that a caller who stops ends the iteration.
func TestUnitStreamsAreAsked(t *testing.T) {
	for path, open := range map[string]func(*Client) iter.Seq2[Message, error]{
		"/api/v1/runs/R/stream":             func(c *Client) iter.Seq2[Message, error] { return c.RunStream(t.Context(), "R", "9") },
		"/api/v1/stacks/S/runs/stream":      func(c *Client) iter.Seq2[Message, error] { return c.StackRunsStream(t.Context(), "S", "9") },
		"/api/v1/worker-pools/P/stream":     func(c *Client) iter.Seq2[Message, error] { return c.WorkerPoolStream(t.Context(), "P", "9") },
		"/api/v1/public-worker-pool/stream": func(c *Client) iter.Seq2[Message, error] { return c.PublicWorkerPoolStream(t.Context(), "9") },
	} {
		s := &scripted{answers: []func(http.ResponseWriter){events("id: 1\nevent: reset\ndata: {\"lastEventId\":\"9\"}\n\n")}}
		for m, err := range open(streaming(t, s)) {
			if err != nil || m.Data != (api.StreamReset{LastEventId: "9"}) {
				t.Errorf("%s yielded %+v, %v", path, m, err)
			}
			break
		}
		if !slices.Equal(s.paths, []string{path}) || !slices.Equal(s.after, []string{"9"}) {
			t.Errorf("asked %q after %q, want %s", s.paths, s.after, path)
		}
	}
}

// broken fails each request, or gives a body that does.
type broken struct{ body bool }

var errAway = errors.New("away")

func (b broken) Do(*http.Request) (*http.Response, error) {
	if b.body {
		return &http.Response{StatusCode: http.StatusBadGateway, Header: http.Header{}, Body: unreadable{}}, nil
	}
	return nil, errAway
}

type unreadable struct{}

func (unreadable) Read([]byte) (int, error) { return 0, errAway }
func (unreadable) Close() error             { return nil }

// TestUnitStreamErrors checks that a refusal and a malformed message are
// yielded at once, and a server that stays away after as many attempts as the
// client retries.
func TestUnitStreamErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		for name, tt := range map[string]struct {
			answer func(http.ResponseWriter)
			tries  int
			want   func(error) bool
		}{
			"a refusal":     {refusal(http.StatusNotFound, "not-found"), 1, func(err error) bool { _, ok := AsProblem(err); return ok }},
			"a proxy's 404": {func(w http.ResponseWriter) { w.WriteHeader(http.StatusNotFound) }, 1, func(err error) bool { _, ok := errors.AsType[*HTTPError](err); return ok }},
			"no gateway":    {func(w http.ResponseWriter) { w.WriteHeader(http.StatusBadGateway) }, 2, func(err error) bool { _, ok := errors.AsType[*HTTPError](err); return ok }},
			"a message":     {events("event: log\ndata: {\n\n"), 1, func(err error) bool { return errors.Is(err, errMessage) }},
			"an end":        {events("event: end\ndata: {\n\n"), 1, func(err error) bool { return errors.Is(err, errMessage) }},
		} {
			s := &scripted{answers: []func(http.ResponseWriter){tt.answer}}
			got, err := read(streaming(t, s).RunStream(t.Context(), "R", ""))
			if len(got) != 0 || !tt.want(err) || len(s.after) != tt.tries {
				t.Errorf("%s: %q, %v after %d tries, want %d", name, got, err, len(s.after), tt.tries)
			}
		}
		for _, b := range []broken{{}, {body: true}} {
			c, err := New("http://example.test", WithRetry(NoRetry), WithHTTPClient(b))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := read(c.RunStream(t.Context(), "R", "")); !errors.Is(err, errAway) {
				t.Errorf("a server away: %v", err)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		s := &scripted{answers: []func(http.ResponseWriter){func(w http.ResponseWriter) { cancel(); events("")(w) }}}
		if _, err := read(streaming(t, s).RunStream(ctx, "R", "")); !errors.Is(err, context.Canceled) {
			t.Errorf("a caller that left: %v", err)
		}
		waiting, stop := context.WithTimeout(t.Context(), time.Second)
		defer stop()
		s = &scripted{answers: []func(http.ResponseWriter){events("retry: later\n\n")}}
		if _, err := read(streaming(t, s).RunStream(waiting, "R", "")); !errors.Is(err, context.DeadlineExceeded) || len(s.after) != 1 {
			t.Errorf("a caller that left between two connections: %v", err)
		}
	})
}

// TestUnitStreamMessageTypes checks that every message type a stream of the
// API describes is read as the schema it names.
func TestUnitStreamMessageTypes(t *testing.T) {
	var doc struct {
		Paths map[string]map[string]struct {
			Messages map[string]string `yaml:"x-infraweave-stream-messages"` //nolint:tagliatelle // the extension's name
		} `yaml:"paths"`
	}
	b, err := repofiles.Read(t, "api/api.openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for path, operations := range doc.Paths {
		for _, op := range operations {
			for kind, schema := range op.Messages {
				seen[kind] = true
				v, err := decode(kind, []byte("{}"))
				if _, known := decoders[kind]; !known || err != nil {
					t.Errorf("%s: %s is not read: %v", path, kind, err)
				}
				if got := strings.TrimPrefix(fmt.Sprintf("%T", v), "api."); got != schema[strings.LastIndex(schema, "/")+1:] {
					t.Errorf("%s: %s is read as %s, want %s", path, kind, got, schema)
				}
			}
		}
	}
	if len(seen) != len(decoders) {
		t.Errorf("the API describes %v", seen)
	}
}
