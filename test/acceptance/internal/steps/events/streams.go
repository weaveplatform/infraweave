package events

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/sql/notify"
	"github.com/weaveplatform/infraweave/pkg/sdk"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// keepAlive is how often an idle stream sends a comment.
const keepAlive = 15 * time.Second

// message is one server-sent event.
type message struct{ id, kind, data string }

// stream is a client that reads one stream over any number of connections.
type stream struct {
	mu         sync.Mutex
	path       string
	header     http.Header
	last       string
	messages   []message
	comments   int
	closed     bool
	disconnect context.CancelFunc
}

func (s *stream) read(body io.ReadCloser) {
	defer body.Close()
	var m message
	lines := bufio.NewReader(body)
	for {
		line, err := lines.ReadString('\n')
		if err != nil {
			break
		}
		line = strings.TrimSuffix(line, "\n")
		field, value, _ := strings.Cut(line, ": ")
		s.mu.Lock()
		if strings.HasPrefix(line, ":") {
			s.comments++
			s.mu.Unlock()
			continue
		}
		switch field {
		case "id":
			m.id = value
			s.last = value
		case "event":
			m.kind = value
		case "data":
			m.data = value
		case "":
			if m.data != "" {
				s.messages = append(s.messages, m)
			}
			m = message{}
		}
		s.mu.Unlock()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
}

func (s *stream) sent() []message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.messages)
}

// ended is the reason of the stream's last message once its connection is
// closed, empty while it is open or when it was cut.
func (s *stream) ended() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.closed || len(s.messages) == 0 {
		return ""
	}
	last := s.messages[len(s.messages)-1]
	var end api.StreamEnd
	if last.kind != "end" || json.Unmarshal([]byte(last.data), &end) != nil {
		return ""
	}
	return string(end.Reason)
}

type streams struct {
	w    *harness.World
	open map[string]*stream
}

func registerStreams(sc *godog.ScenarioContext, w *harness.World) {
	s := &streams{w: w, open: map[string]*stream{}}
	sc.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		for _, one := range s.open {
			one.disconnect()
		}
		return ctx, nil
	})
	sc.Step(`^token "(\w+)" opens the stream "(\w+)" of "GET ([^"]+)" through ([AB])$`, func(ctx context.Context, token, name, path, replica string) error {
		return s.connect(ctx, token, name, path, replica, "")
	})
	sc.Step(`^token "(\w+)" opens the stream "(\w+)" of "GET ([^"]+)" after the message "([^"]+)" through ([AB])$`, s.connectAfter)
	sc.Step(`^the stream "(\w+)" goes on with token "(\w+)" through ([AB])$`, func(ctx context.Context, name, token, replica string) error {
		one := s.open[name]
		one.disconnect()
		return s.connect(ctx, token, name, one.path, replica, one.last)
	})
	// A stream sends what is fanned out after it opened, which an event of a
	// change made before that may be.
	harness.ProcessOnly(sc, `^the events so far have reached every consumer$`, func(ctx context.Context) error {
		return deps.Eventually(ctx, "the fan-out", func(ctx context.Context) (bool, error) {
			waiting, err := w.Query(ctx, "SELECT count(*) FROM events WHERE fanned_out_at IS NULL")
			return strings.TrimSpace(waiting) == "0", err
		})
	})
	sc.Step(`^the stream "(\w+)" is disconnected$`, func(name string) { s.open[name].disconnect() })
	sc.Step(`^token "(\w+)" has (\d+) streams of "GET ([^"]+)" open through ([AB])$`, func(ctx context.Context, token string, n int, path, replica string) error {
		for i := range n {
			if err := s.connect(ctx, token, fmt.Sprintf("held%d", i), path, replica, ""); err != nil {
				return err
			}
		}
		return nil
	})
	sc.Step(`^the stream "(\w+)" eventually holds the whole log:$`, func(ctx context.Context, name string, want *godog.DocString) error {
		return s.has(ctx, name, strings.Split(want.Content, "\n"), logOf)
	})
	sc.Step(`^the stream "(\w+)" eventually holds "([^"]*)"$`, func(ctx context.Context, name, want string) error {
		return s.has(ctx, name, listed(w.Resolve(want)), s.changes)
	})
	sc.Step(`^the stream "(\w+)" holds "([^"]*)" after its next comment$`, func(ctx context.Context, name, want string) error {
		if err := s.commented(ctx, name, 1); err != nil {
			return err
		}
		return s.has(ctx, name, listed(w.Resolve(want)), s.changes)
	})
	sc.Step(`^the stream "(\w+)" holds each state's log as token "(\w+)" reads it through ([AB])$`, s.polled)
	sc.Step(`^token "(\w+)" asks for the stream of "GET ([^"]+)" after the message "([^"]+)" through ([AB])$`, func(ctx context.Context, token, path, last, replica string) error {
		_, err := w.Do(ctx, replica, token, http.MethodGet, path, nil, sdk.Header{Name: "Last-Event-ID", Value: last})
		return err
	})
	sc.Step(`^the stream "(\w+)" stays open for (\d+) more comments$`, s.commented)
	sc.Step(`^the stream "(\w+)" eventually ends with "([a-z-]+)"$`, func(ctx context.Context, name, reason string) error {
		return deps.Eventually(ctx, "the stream's end", func(context.Context) (bool, error) { return s.open[name].ended() == reason, nil })
	})
	harness.ProcessOnly(sc, `^server ([AB]) stops$`, func(ctx context.Context, replica string) error {
		if replica == "B" {
			return w.Servers[1].Stop(ctx)
		}
		return w.Servers[0].Stop(ctx)
	})
	harness.ProcessOnly(sc, `^the servers lose their listening connections while token "(\w+)" sends "POST ([^"]+)" with '([^']*)' through ([AB])$`, s.deaf)
	sc.Step(`^another key of the accountAdmin tenant, which expires in (\d+) seconds, is exchanged through ([AB]) for token "(\w+)"$`, s.expiring)
}

// listed is a step's list, separated by "; ", which "" makes empty.
func listed(text string) []string {
	if text == "" {
		return []string{}
	}
	return strings.Split(text, "; ")
}

func (s *streams) connectAfter(ctx context.Context, token, name, path, last, replica string) error {
	return s.connect(ctx, token, name, path, replica, last)
}

func (s *streams) connect(ctx context.Context, token, name, path, replica, last string) error {
	path = s.w.Resolve(path)
	one := s.open[name]
	if one == nil {
		one = &stream{path: path}
		s.open[name] = one
	}
	// The scenario's After, not the step's end, closes the connection.
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	one.disconnect = cancel
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.w.Base(replica)+path, http.NoBody)
	if err != nil {
		return fmt.Errorf("stream request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+s.w.Tokens[token])
	req.Header.Set("Accept", "text/event-stream")
	if last != "" {
		req.Header.Set("Last-Event-ID", last)
	}
	client := *s.w.SignedClient()
	client.Timeout = 0
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("open the stream: %w", err)
	}
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" ||
		resp.Header.Get("Cache-Control") != "no-store" || resp.Header.Get("X-Accel-Buffering") != "no" {
		body, _ := io.ReadAll(resp.Body)
		return errors.Join(fmt.Errorf("%w: the stream answered %d %v %s", harness.ErrStep, resp.StatusCode, resp.Header, body), resp.Body.Close())
	}
	one.mu.Lock()
	one.closed, one.header = false, resp.Header
	one.mu.Unlock()
	go one.read(resp.Body)
	return nil
}

// has waits until render makes want of what the stream sent.
func (s *streams) has(ctx context.Context, name string, want []string, render func([]message) ([]string, error)) error {
	var got []string
	err := deps.Eventually(ctx, "the stream's messages", func(context.Context) (bool, error) {
		var err error
		got, err = render(s.open[name].sent())
		return slices.Equal(got, want), err
	})
	if err != nil {
		return fmt.Errorf("the stream %s sent\n%s\nwant\n%s\n%w", name, strings.Join(got, "\n"), strings.Join(want, "\n"), err)
	}
	return nil
}

// logOf is a run's log as its stream sent it: a line for each state it
// entered and each line it wrote there.
func logOf(messages []message) ([]string, error) {
	var out []string
	for _, m := range messages {
		switch m.kind {
		case "state":
			var entered api.RunStateEntered
			if err := json.Unmarshal([]byte(m.data), &entered); err != nil {
				return nil, fmt.Errorf("a state message: %w", err)
			}
			out = append(out, fmt.Sprintf("== %s %d", entered.State, entered.StateVersion))
		case "log":
			var lines api.RunLogLines
			if err := json.Unmarshal([]byte(m.data), &lines); err != nil {
				return nil, fmt.Errorf("a log message: %w", err)
			}
			if lines.NextToken != m.id {
				return nil, fmt.Errorf("%w: the lines' token %s is not the message's id %s", harness.ErrStep, lines.NextToken, m.id)
			}
			for _, l := range lines.Messages {
				out = append(out, l.Message)
			}
		}
	}
	return out, nil
}

// polled checks the lines the stream sent in each state against those a poll
// of the state reads.
func (s *streams) polled(ctx context.Context, name, token, replica string) error {
	sent := map[api.RunStateEntered][]api.LogMessage{}
	var entered []api.RunStateEntered
	for _, m := range s.open[name].sent() {
		switch m.kind {
		case "state":
			var one api.RunStateEntered
			if err := json.Unmarshal([]byte(m.data), &one); err != nil {
				return fmt.Errorf("a state message: %w", err)
			}
			entered = append(entered, one)
		case "log":
			var lines api.RunLogLines
			if err := json.Unmarshal([]byte(m.data), &lines); err != nil {
				return fmt.Errorf("a log message: %w", err)
			}
			at := entered[len(entered)-1]
			sent[at] = append(sent[at], lines.Messages...)
		}
	}
	for _, at := range entered {
		path := fmt.Sprintf("/api/v1/runs/{run}/logs?state=%s&stateVersion=%d", at.State, at.StateVersion)
		r, err := s.w.Do(ctx, replica, token, http.MethodGet, path, nil)
		if err != nil {
			return err
		}
		var read struct {
			Messages []api.LogMessage `json:"messages"`
		}
		if err := json.Unmarshal(r.Body, &read); err != nil {
			return fmt.Errorf("the state's log: %w", err)
		}
		if !slices.Equal(read.Messages, sent[at]) {
			return fmt.Errorf("%w: in %s the stream sent %v and a poll reads %v", harness.ErrStep, at.State, sent[at], read.Messages)
		}
	}
	return nil
}

// changes is what the messages of an event stream say, sorted, because two
// events may arrive in another order than they happened.
func (s *streams) changes(messages []message) ([]string, error) {
	out := []string{}
	for _, m := range messages {
		var text string
		var err error
		switch m.kind {
		case "run_updated":
			var e api.EventRunUpdated
			err = json.Unmarshal([]byte(m.data), &e)
			text = "run " + e.Run.Id + " " + e.State
		case "worker_updated":
			var e api.EventWorkerUpdated
			err = json.Unmarshal([]byte(m.data), &e)
			text = "worker " + string(e.Change) + " " + e.Worker.Status
		case "policy_evaluated":
			var e api.EventPolicyEvaluated
			err = json.Unmarshal([]byte(m.data), &e)
			text = "policy " + e.Policy + " " + e.Outcome
		case "drift_detected":
			var e api.EventDriftDetected
			err = json.Unmarshal([]byte(m.data), &e)
			text = "drift of run " + e.Run.Id
		case "end":
			continue
		default:
			text = m.kind
		}
		if err != nil {
			return nil, fmt.Errorf("a %s message: %w", m.kind, err)
		}
		out = append(out, text)
	}
	slices.Sort(out)
	return out, nil
}

func (s *streams) commented(ctx context.Context, name string, more int) error {
	one := s.open[name]
	count := func() (int, bool) {
		one.mu.Lock()
		defer one.mu.Unlock()
		return one.comments, one.closed
	}
	start, _ := count()
	ctx, cancel := context.WithTimeout(ctx, time.Duration(more+1)*keepAlive)
	defer cancel()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		got, closed := count()
		if closed {
			return fmt.Errorf("%w: the stream closed after %d comments", harness.ErrStep, got-start)
		}
		if got-start >= more {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %d comments: %w", harness.ErrStep, got-start, ctx.Err())
		case <-tick.C:
		}
	}
}

// deaf sends the request while no server can keep a connection it listens
// on, so its notifications reach none of them.
func (s *streams) deaf(ctx context.Context, token, path, body, replica string) error {
	cut := func() error {
		_, err := s.w.Query(ctx, "SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity WHERE application_name = "+harness.Literal(notify.ApplicationName))
		return err
	}
	if err := cut(); err != nil {
		return err
	}
	ctx, done := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		for ctx.Err() == nil {
			_ = cut()
		}
	}()
	err := s.w.SendAs(context.WithoutCancel(ctx), `token "`+token+`"`, http.MethodPost, path, body, replica)
	done()
	<-stopped
	return err
}

func (s *streams) expiring(ctx context.Context, seconds int, replica, name string) error {
	key := harness.AccountAdmin
	key.Key = kernel.NewULID().String()
	db, err := s.w.Database(ctx)
	if err != nil {
		return err
	}
	if err := key.Seed(ctx, db); err != nil {
		return fmt.Errorf("seed the key: %w", err)
	}
	if _, err := s.w.Query(ctx, fmt.Sprintf("UPDATE api_keys SET expires_at = now() + make_interval(secs => %d) WHERE id = '%s'", seconds, harness.UUIDOf(key.Key))); err != nil {
		return err
	}
	r, err := s.w.Do(ctx, replica, "", http.MethodPost, "/api/v1/auth/token", map[string]string{"id": key.Key, "secret": key.Secret()})
	var user struct {
		JWT string `json:"jwt"`
	}
	if err = errors.Join(err, json.Unmarshal(r.Body, &user)); err != nil || user.JWT == "" {
		return fmt.Errorf("%w: the exchange answered %d %s: %w", harness.ErrStep, r.Status, r.Body, err)
	}
	s.w.Tokens[name] = user.JWT
	return nil
}
