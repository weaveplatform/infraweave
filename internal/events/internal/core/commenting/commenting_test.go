package commenting_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/commenting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	vcsapi "github.com/weaveplatform/infraweave/internal/vcs/api"
)

var errDown = errors.New("the database is away")

type comments struct {
	vcsapi.Comments
	got []vcsapi.PullRequestComment
	err error
	in  bool
}

func (c *comments) Upsert(_ context.Context, _ kernel.AccountID, comment vcsapi.PullRequestComment) error {
	if !c.in {
		return queue.ErrNoTransaction
	}
	c.got = append(c.got, comment)
	return c.err
}

func (c *comments) sink() *commenting.Service {
	return commenting.New(commenting.Deps{Comments: c, Atomic: func(ctx context.Context, run func(context.Context) error) error {
		c.in = true
		defer func() { c.in = false }()
		return run(ctx)
	}})
}

func message(rule string) port.Message {
	policy, request := kernel.NewULID(), kernel.NewULID()
	return port.Message{
		Delivery: port.Delivery{
			Key:    port.Key{Account: kernel.NewULID(), EventID: kernel.NewULID(), Sink: "pull_request", Target: policy.String() + "/" + request.String()},
			Policy: policy, Rule: json.RawMessage(rule), State: port.Enqueued,
		},
		Occurrence: port.Occurrence{Event: outbox.Event{Kind: runsapi.UpdatedKind, Space: kernel.NewULID().String()}},
		Text:       func(_ context.Context, template string) (string, error) { return "rendered: " + template, nil },
	}
}

func TestUnitACommentIsQueuedForItsPullRequest(t *testing.T) {
	c := &comments{}
	s := c.sink()
	m := message(`{"body":"Ready.","truncate_body":true}`)
	if after, err := s.Deliver(t.Context(), m); err != nil || after != nil || s.Name() != "pull_request" {
		t.Fatal(after != nil, err)
	}
	got := c.got[0]
	_, request, _ := strings.Cut(m.Target, "/")
	if got.PullRequest.String() != request || got.Body != "Ready." || !got.Truncate || got.Policy != m.Policy || got.Space.String() != m.Event.Space {
		t.Errorf("queued %+v of %+v", got, m)
	}
	m.Event.Space = ""
	if _, err := s.Deliver(t.Context(), m); err != nil || c.got[1].Space != m.Account || c.got[1].DedupKey != got.DedupKey {
		t.Errorf("another attempt queues %+v, %v", c.got[1], err)
	}
}

func TestUnitADeduplicationKeyIsOneCommentOfAnAccount(t *testing.T) {
	c := &comments{}
	s := c.sink()
	key := func(m port.Message) string {
		t.Helper()
		if _, err := s.Deliver(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		k := c.got[len(c.got)-1].DedupKey
		if !strings.HasPrefix(k, "notification:") {
			t.Errorf("the key %q can be a plan comment's", k)
		}
		return k
	}
	const rule = `{"body":"b","deduplication_key":"plan:01KACME0000000000000000001 --> ü"}`
	one, two, other, none := message(rule), message(rule), message(rule), message(`{"body":"b"}`)
	two.Account = one.Account
	if key(one) != key(two) {
		t.Error("one key of an account names two comments")
	}
	if key(one) == key(other) {
		t.Error("two accounts share a comment")
	}
	again := none
	again.EventID = kernel.NewULID()
	if key(none) == key(again) {
		t.Error("two events without a key share a comment")
	}
}

func TestUnitACommentWithoutABodySaysWhatHappened(t *testing.T) {
	for kind, want := range map[string]string{
		runsapi.UpdatedKind: "event.run_updated.run.state", registryapi.VersionUpdatedKind: "event.module_version.version.number", internalerror.Kind: "event.internal_error.message",
	} {
		c := &comments{}
		m := message(`{"body":" "}`)
		m.Event.Kind = kind
		if _, err := c.sink().Deliver(t.Context(), m); err != nil || !strings.HasPrefix(c.got[0].Body, "rendered: ") || !strings.Contains(c.got[0].Body, want) {
			t.Errorf("%s says %+v, %v", kind, c.got, err)
		}
	}
	m := message(`{}`)
	m.Text = func(context.Context, string) (string, error) { return "", errDown }
	if _, err := (&comments{}).sink().Deliver(t.Context(), m); !errors.Is(err, errDown) {
		t.Errorf("without its text: %v", err)
	}
}

func TestUnitACommentThatCannotBeQueued(t *testing.T) {
	job := queue.Job{Attempt: 1, MaxAttempts: 5}
	for _, tc := range []struct {
		name    string
		change  func(*port.Message)
		err     error
		skipped bool
		ends    bool
	}{
		{"closed since", nil, vcsapi.ErrCommentNotFound, true, false},
		{"too long", nil, vcsapi.ErrCommentTooLong, false, true},
		{"refused text", nil, vcsapi.ErrCommentInput, false, true},
		{"no database", nil, errDown, false, false},
		{"no pull request", func(m *port.Message) { m.Target = m.Policy.String() }, nil, false, true},
		{"no rule", func(m *port.Message) { m.Rule = nil }, nil, false, true},
		{"another rule", func(m *port.Message) { m.Rule = json.RawMessage(`[]`) }, nil, false, true},
	} {
		c := &comments{err: tc.err}
		m := message(`{"body":"b"}`)
		if tc.change != nil {
			tc.change(&m)
		}
		_, err := c.sink().Deliver(t.Context(), m)
		skip, skipped := errors.AsType[*port.Skip](err)
		if err == nil || skipped != tc.skipped || job.Ends(err) != tc.ends || (skipped && skip.Reason != "The pull request is no longer open.") {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}
