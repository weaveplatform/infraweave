package rendering_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"

	eventsapi "github.com/weaveplatform/infraweave/internal/events/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/rendering"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

var errDown = errors.New("the log store is down")

// forGood reports whether err ends a job on its first attempt.
func forGood(err error) bool { return queue.Job{Attempt: 1, MaxAttempts: 5}.Ends(err) }

// logs are a run's logs by phase.
type logs struct {
	tails   map[kernel.RunState]runsapi.LogTail
	run     kernel.ULID
	through int64
	reads   int
	err     error
}

func (l *logs) PhaseLog(_ context.Context, _ kernel.AccountID, run kernel.ULID, phase kernel.RunState, through int64, _ int) (runsapi.LogTail, error) {
	l.run, l.through, l.reads = run, through, l.reads+1
	return l.tails[phase], l.err
}

const input = `{"account":{"name":"acme"},"run_updated":{"state":"FINISHED","timing":[1700000000000000001],
	"run":{"commit":{"message":"${{ fail(\"evaluated\") }}"},"changes":[{"action":"added"},{"action":"deleted"}]}}}`

func message(t *testing.T, kind string, document any) port.Message {
	t.Helper()
	raw, err := json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	return port.Message{
		Delivery: port.Delivery{Key: port.Key{Account: kernel.NewULID()}},
		Occurrence: port.Occurrence{
			Event: outbox.Event{ID: kernel.NewULID(), Kind: kind, Document: raw, Sequence: 7, OccurredAt: time.Date(2026, 12, 27, 9, 30, 0, 0, time.UTC)},
			Input: json.RawMessage(input),
		},
	}
}

func updated(t *testing.T) (port.Message, kernel.ULID) {
	t.Helper()
	run := kernel.NewULID()
	return message(t, runsapi.UpdatedKind, map[string]any{"run": map[string]any{"id": run}}), run
}

func expression(t *testing.T) *expr.Registry {
	t.Helper()
	registry, err := expr.NewRegistry(expr.Defaults(), rendering.Surface())
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

func text(t *testing.T, l runsapi.PhaseLogs, m port.Message) *rendering.Text {
	t.Helper()
	out, err := rendering.New(expression(t), l).For(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestUnitMessageTemplates(t *testing.T) {
	m, _ := updated(t)
	r := text(t, &logs{}, m)
	for template, want := range map[string]string{
		"":                                  "",
		"no template":                       "no template",
		"$${{ kept }}":                      "${{ kept }}",
		"${{ event.account.name }} is done": "acme is done",
		// A template that is one expression is text too.
		"${{ size(event.run_updated.run.changes) }}":                       "2",
		"${{ event.run_updated.timing[0] }}":                               "1700000000000000001",
		`${{ event.run_updated.run.changes.map(c, c.action).join(", ") }}`: "added, deleted",
		// What a value holds is never a template.
		"${{ event.run_updated.run.commit.message }}": `${{ fail("evaluated") }}`,
		"${{ now }}":               "2026-12-27T09:30:00Z",
		strings.Repeat("x", 1<<20): strings.Repeat("x", 1<<20),
	} {
		if got, err := r.Render(t.Context(), template); err != nil || got != want {
			t.Errorf("%.60s renders %.80q, %v, want %.80q", template, got, err, want)
		}
	}
	got, err := r.Rule(t.Context(), json.RawMessage(`{"endpoint_id":"pager","payload":{
		"${{ event }}":"${{ event.account.name }}","nested":[{"deep":"${{ event.run_updated.state }}!"},17000000000000000001,1.50,true,null]},"headers":{"X":"${{ event.account.name }}"}}`))
	const want = `{"endpoint_id":"pager","headers":{"X":"acme"},"payload":{"${{ event }}":"acme","nested":[{"deep":"FINISHED!"},17000000000000000001,1.50,true,null]}}`
	if err != nil || string(got) != want {
		t.Errorf("rule %s, %v, want %s", got, err, want)
	}
	if got, err := r.Rule(t.Context(), nil); got != nil || err != nil {
		t.Errorf("no rule renders %s, %v", got, err)
	}
	first, err := r.Render(t.Context(), "${{ random.uuid() }}")
	again, _ := text(t, &logs{}, m).Render(t.Context(), "${{ random.uuid() }}")
	if err != nil || first != again {
		t.Errorf("a retry renders %s, not %s: %v", again, first, err)
	}
}

func TestUnitABadTemplateFailsForGood(t *testing.T) {
	m, _ := updated(t)
	r := text(t, &logs{}, m)
	for rule, want := range map[string]string{
		`{"message":"${{ event.run_updated.run.commit.nothing }}"}`: "the template of message can't be rendered: ",
		`{"payload":{"a":["ok","${{ nope }}"]}}`:                    "the template of payload.a[1] can't be rendered: 1:5: undeclared reference to 'nope'",
		`{"message":"${{ unclosed"}`:                                "never closed",
		`{"message":"${{ logs(\"destroying\") }}"}`:                 `There is no phase "destroying": logs takes applying, initializing, planning, preparing`,
		`{"message":"${{ fail(\"stop here\") }}"}`:                  "stop here",
	} {
		_, err := r.Rule(t.Context(), json.RawMessage(rule))
		if err == nil || !forGood(err) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s fails with %v, want %q for good", rule, err, want)
		}
	}
	if _, err := r.Rule(t.Context(), json.RawMessage(`{`)); err == nil {
		t.Error("an undecodable rule renders")
	}
	if _, err := rendering.New(nil, nil).For(port.Message{}); err == nil {
		t.Error("a message without an event renders")
	}
}

func TestUnitLogsOfEachPhase(t *testing.T) {
	m, run := updated(t)
	l := &logs{tails: map[kernel.RunState]runsapi.LogTail{
		kernel.RunStateInitializing: {Text: "init\n"},
		kernel.RunStatePreparing:    {Text: "prepare\n"},
		kernel.RunStatePlanning:     {Text: "é plan ***\n", Cut: true},
	}}
	r := text(t, l, m)
	const template = `${{ logs(initializing) }}|${{ logs(preparing) }}|${{ logs(planning) }}|${{ logs("applying") }}|`
	for range 2 {
		got, err := r.Render(t.Context(), template)
		if want := "init\n|prepare\n|[truncated]\né plan ***\n||"; err != nil || got != want {
			t.Errorf("%q, %v, want %q", got, err, want)
		}
	}
	if l.reads != 4 || l.run != run || l.through != 7 {
		t.Errorf("%d reads of run %s through %d", l.reads, l.run, l.through)
	}
	l.err = errDown
	if _, err := text(t, l, m).Render(t.Context(), template); !errors.Is(err, errDown) || forGood(err) {
		t.Errorf("an unreadable log fails with %v, want a retry", err)
	}
}

func TestUnitLogsOfEventsWithoutAPhase(t *testing.T) {
	run := kernel.NewULID()
	const template = "[${{ logs(planning) }}]"
	for name, tt := range map[string]struct {
		m       port.Message
		want    string
		through int64
	}{
		"a failure of a run":  {message(t, internalerror.Kind, internalerror.Document{Error: "e", Run: &run}), "[plan]", math.MaxInt64},
		"a failure of no run": {message(t, internalerror.Kind, internalerror.Document{Error: "e"}), "[]", 0},
		"no run at all":       {message(t, "worker_usage", map[string]any{}), "[]", 0},
	} {
		t.Run(name, func(t *testing.T) {
			l := &logs{tails: map[kernel.RunState]runsapi.LogTail{kernel.RunStatePlanning: {Text: "plan"}}}
			if got, err := text(t, l, tt.m).Render(t.Context(), template); err != nil || got != tt.want || l.through != tt.through {
				t.Errorf("%q through %d, %v", got, l.through, err)
			}
		})
	}
	for _, kind := range []string{runsapi.UpdatedKind, internalerror.Kind} {
		if _, err := text(t, &logs{}, message(t, kind, []int{1})).Render(t.Context(), template); err == nil || forGood(err) {
			t.Errorf("an undecodable %s renders: %v", kind, err)
		}
	}
}

// TestUnitCopiedEventTextIsNoTemplate renders rules a policy wrote from the
// event as Literal shows it.
func TestUnitCopiedEventTextIsNoTemplate(t *testing.T) {
	m, _ := updated(t)
	m.Input = json.RawMessage(`{"account":{"name":"acme"},"run_updated":{"note":"${{ logs(planning) }}","username":"$","state":"{{ logs(planning) }}"}}`)
	seen, literals, err := expr.Literal(m.Input)
	if err != nil {
		t.Fatal(err)
	}
	var event struct {
		Run struct {
			Note     string `json:"note"`
			Username string `json:"username"`
			State    string `json:"state"`
		} `json:"run_updated"` //nolint:tagliatelle // the policy input's name
	}
	if err := json.Unmarshal(seen, &event); err != nil {
		t.Fatal(err)
	}
	e := event.Run
	rule, err := json.Marshal(map[string]any{
		"copied": e.Note, "joined": e.Username + e.State, "prefixed": "$" + e.State, e.Note: "name",
		"mixed": e.Note + " by ${{ event.account.name }}: ${{ event.run_updated.note }}, ${{ logs(planning) }}",
	})
	if err != nil {
		t.Fatal(err)
	}
	l := &logs{tails: map[kernel.RunState]runsapi.LogTail{kernel.RunStatePlanning: {Text: "a log" + e.Username}}}
	out, err := text(t, l, m).Rule(t.Context(), rule)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]string
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	const literal = "${{ logs(planning) }}"
	want := map[string]string{
		"copied": literal, "joined": literal, "prefixed": literal, literal: "name",
		"mixed": literal + " by acme: " + literal + ", a log\ufffd",
	}
	if !maps.Equal(got, want) {
		t.Errorf("rendered\n%q\nwant\n%q", got, want)
	}
	if e.Username == "$" || literals.Restore(string(out)) != string(out) {
		t.Errorf("the text sent holds a mark: %q", out)
	}
	m.Input = json.RawMessage(`{"a":1} `)
	r := text(t, l, m)
	if got, err := r.Rule(t.Context(), json.RawMessage(`{"a":"b"}`)); err != nil || string(got) != `{"a":"b"}` {
		t.Errorf("plain text renders %s, %v", got, err)
	}
}

func TestUnitEachKindHasWordsThatRender(t *testing.T) {
	for kind, document := range map[string]string{
		runsapi.UpdatedKind:            `{"run_updated":{"stack":{"name":"Infra"},"run":{"state":"FINISHED"},"urls":{"run":"https://iw.example.com/r"}}}`,
		registryapi.VersionUpdatedKind: `{"module_version":{"version":{"number":"1.0.0","state":"ACTIVE"},"module":{"name":"net"}}}`,
		internalerror.Kind:             `{"internal_error":{"error":"broke","message":"why"}}`,
		eventsapi.WorkerUsageKind:      `{"worker_usage":{"message":"nearly used up"}}`,
	} {
		m := message(t, kind, json.RawMessage(`{}`))
		m.Input = json.RawMessage(document)
		m.Rule = json.RawMessage(strconv.Quote(rendering.Words(kind)))
		out, err := rendering.New(expression(t), &logs{}).Message(t.Context(), m)
		if err != nil || strings.Contains(string(out.Rule), "${{") || string(out.Rule) == `""` {
			t.Errorf("%s says %s, %v", kind, out.Rule, err)
		}
		if said, err := out.Text(t.Context(), "plain"); said != "plain" || err != nil {
			t.Errorf("%s: a text without expressions is %q, %v", kind, said, err)
		}
	}
	if w := rendering.Words("another"); w != "" {
		t.Errorf("a kind without words has %q", w)
	}
}

// TestUnitAValueInMarkupIsEscaped renders a rule for a sink whose message is
// markup, and for one that has none.
func TestUnitAValueInMarkupIsEscaped(t *testing.T) {
	m, _ := updated(t)
	m.Input = json.RawMessage(`{"commit":"<!channel> & <https://evil.example|link>"}`)
	l := &logs{tails: map[kernel.RunState]runsapi.LogTail{kernel.RunStatePlanning: {Text: "<!here>"}}}
	const rule = `{"message":"*bold* <https://docs.example.com|docs> ${{ event.commit }} ${{ logs(planning) }}","thread_key":"${{ event.commit }}"}`
	render := func(m port.Message) map[string]string {
		t.Helper()
		m.Rule = json.RawMessage(rule)
		out, err := rendering.New(expression(t), l).Message(t.Context(), m)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]string
		if err := json.Unmarshal(out.Rule, &got); err != nil {
			t.Fatal(err)
		}
		// The sink escapes the text it writes itself.
		if got["own"], err = out.Text(t.Context(), "${{ event.commit }}"); err != nil {
			t.Fatal(err)
		}
		return got
	}
	const value = "<!channel> & <https://evil.example|link>"
	want := map[string]string{"message": "*bold* <https://docs.example.com|docs> " + value + " <!here>", "thread_key": value, "own": value}
	if got := render(m); !maps.Equal(got, want) {
		t.Errorf("without markup %q, want %q", got, want)
	}
	m.Escape = func(member, value string) string {
		if member != "message" {
			return value
		}
		return strings.NewReplacer("<", "(", ">", ")").Replace(value)
	}
	want["message"] = "*bold* <https://docs.example.com|docs> (!channel) & (https://evil.example|link) (!here)"
	if got := render(m); !maps.Equal(got, want) {
		t.Errorf("with markup %q, want %q", got, want)
	}
}

// TestUnitAMessageThatIsAllValueIsEscaped renders messages that hold nothing
// but one expression. A list is inserted as JSON, which has no angle brackets.
func TestUnitAMessageThatIsAllValueIsEscaped(t *testing.T) {
	m, _ := updated(t)
	m.Input = json.RawMessage(`{"commit":"<!channel>","names":["<!here>"]}`)
	m.Escape = func(_, value string) string {
		return strings.NewReplacer("<", "(", ">", ")").Replace(value)
	}
	l := &logs{tails: map[kernel.RunState]runsapi.LogTail{kernel.RunStatePlanning: {Text: "<!here>"}}}
	for template, want := range map[string]string{
		"${{ event.commit }}": "(!channel)", "${{ event.names }}": `["\u003c!here\u003e"]`, "${{ logs(planning) }}": "(!here)",
	} {
		rule, err := json.Marshal(map[string]string{"message": template})
		if err != nil {
			t.Fatal(err)
		}
		m.Rule = rule
		out, err := rendering.New(expression(t), l).Message(t.Context(), m)
		if err != nil {
			t.Fatal(err)
		}
		var got map[string]string
		if err := json.Unmarshal(out.Rule, &got); err != nil || got["message"] != want {
			t.Errorf("%s is %q, %v, want %q", template, got["message"], err, want)
		}
	}
}
