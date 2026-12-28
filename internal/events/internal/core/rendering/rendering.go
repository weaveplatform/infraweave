package rendering

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// name is the surface's, event its variable and logs its function.
const (
	name  = "notification"
	event = "event"
	logs  = "logs"
)

// MaxLog is how much of a phase's log a message can hold, in bytes.
//
// ref: decision 0015 § "HTTP delivery"
const MaxLog = 64 << 10

// Truncated starts a log whose beginning is left out.
const Truncated = "[truncated]"

// phases are the states whose logs a template reads, by the name it uses.
var phases = map[string]kernel.RunState{
	"initializing": kernel.RunStateInitializing,
	"preparing":    kernel.RunStatePreparing,
	"planning":     kernel.RunStatePlanning,
	"applying":     kernel.RunStateApplying,
}

// Surface is the notification text's: event, logs, and a variable per phase
// that holds its own name, so that logs(planning) needs no quotes.
func Surface() expr.Surface {
	out := expr.Surface{
		Name:      name,
		Text:      true,
		Variables: []expr.Variable{{Name: event}},
		Loaders:   []expr.Loader{{Name: logs, Doc: "Returns the end of the log the run wrote in a phase, empty when it did not run."}},
	}
	for _, phase := range slices.Sorted(maps.Keys(phases)) {
		out.Variables = append(out.Variables, expr.Variable{Name: phase, Schema: json.RawMessage(`{"type":"string"}`)})
	}
	return out
}

// Expressions evaluates a template; the expression registry is one.
type Expressions interface {
	Evaluate(ctx context.Context, req expr.Request, in expr.Input) (expr.Result, error)
}

// Service renders notifications.
type Service struct {
	exprs Expressions
	logs  runsapi.PhaseLogs
}

// New renders with exprs and reads logs from l.
func New(exprs Expressions, l runsapi.PhaseLogs) *Service { return &Service{exprs: exprs, logs: l} }

// Text renders one message's strings. It reads each phase's log once and
// serves one goroutine.
type Text struct {
	s      *Service
	in     expr.Input
	m      port.Message
	loaded map[string]string
	// literals are the marks of the event's own text in the rule.
	literals expr.Literals
}

// For is m's text. The event's time and identity fix now and random.*, so
// that a retry sends what the first attempt did.
//
// ref: decision 0024 § "Determinism"
func (s *Service) For(m port.Message) (*Text, error) {
	decoder := json.NewDecoder(bytes.NewReader(m.Input))
	decoder.UseNumber()
	var document map[string]any
	if err := decoder.Decode(&document); err != nil {
		return nil, fmt.Errorf("decode the event to render: %w", err)
	}
	out := &Text{s: s, m: m, loaded: map[string]string{}}
	values := map[string]any{event: document}
	for phase := range phases {
		values[phase] = phase
	}
	out.in = expr.Input{
		Now: m.Event.OccurredAt, Seed: binary.BigEndian.Uint64(m.Event.ID[8:]), Values: values, Load: out.load,
	}
	return out, nil
}

// load answers logs(phase).
func (t *Text) load(ctx context.Context, _, phase string) (string, error) {
	if text, ok := t.loaded[phase]; ok {
		return text, nil
	}
	state, ok := phases[phase]
	if !ok {
		return "", &expr.Failed{Message: fmt.Sprintf("There is no phase %q: logs takes %s.", phase, strings.Join(slices.Sorted(maps.Keys(phases)), ", "))}
	}
	run, through, err := subject(t.m)
	if err != nil {
		return "", err
	}
	var text string
	if run != nil {
		tail, err := t.s.logs.PhaseLog(ctx, kernel.AccountID{ULID: t.m.Account}, *run, state, through, MaxLog)
		if err != nil {
			return "", err //nolint:wrapcheck // the runs domain names the read
		}
		if text = tail.Text; tail.Cut {
			text = Truncated + "\n" + text
		}
		text = t.literals.Clean(text)
	}
	t.loaded[phase] = text
	return text, nil
}

// subject is the run m's event is about and the last of its transitions
// the event knows: a phase the run entered later is not the event's.
func subject(m port.Message) (*kernel.ULID, int64, error) {
	var err error
	switch m.Event.Kind {
	case runsapi.UpdatedKind:
		var updated runsapi.Updated
		if err = json.Unmarshal(m.Event.Document, &updated); err == nil {
			return &updated.Run.ID, m.Event.Sequence, nil
		}
	case internalerror.Kind:
		var failure internalerror.Document
		if err = json.Unmarshal(m.Event.Document, &failure); err == nil {
			return failure.Run, math.MaxInt64, nil
		}
	default:
		return nil, 0, nil
	}
	return nil, 0, fmt.Errorf("decode the event's run: %w", err)
}

// Message is m with its rule rendered and its Text bound.
func (s *Service) Message(ctx context.Context, m port.Message) (port.Message, error) {
	text, err := s.For(m)
	if err != nil {
		return port.Message{}, err
	}
	m.Text = text.Render
	m.Rule, err = text.Rule(ctx, m.Rule)
	return m, err
}

// Render is template with its expressions replaced by their text, which is not
// escaped: a sink lays out the text it writes itself.
func (t *Text) Render(ctx context.Context, template string) (string, error) {
	return t.render(ctx, "the message", template, nil)
}

func (t *Text) render(ctx context.Context, where, template string, escape func(string) string) (string, error) {
	if !strings.Contains(template, "${{") {
		return template, nil
	}
	in := t.in
	in.Escape = escape
	res, err := t.s.exprs.Evaluate(ctx, expr.Request{Surface: name, Form: expr.FormTemplate, Source: template}, in)
	if err != nil {
		_, checked := errors.AsType[*expr.CheckError](err)
		_, failed := errors.AsType[*expr.Failed](err)
		if checked || failed {
			return "", queue.Permanent(fmt.Errorf("the template of %s can't be rendered: %w", where, err)) //nolint:wrapcheck // queue control classification
		}
		return "", fmt.Errorf("render %s: %w", where, err)
	}
	text, _ := res.Value.(string)
	return text, nil
}

// Rule is raw, a rule a notification policy returned, with each of its
// strings rendered, at any depth. The names of its members are no templates.
// What a template inserts is escaped as the sink says. What the policy copied
// from the event cannot be told from its own words, and is the event's text.
func (t *Text) Rule(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
	if raw == nil {
		return nil, nil
	}
	var err error
	if _, t.literals, err = expr.Literal(t.m.Input); err != nil {
		return nil, queue.Permanent(fmt.Errorf("tell the event's text from the rule's: %w", err)) //nolint:wrapcheck // queue control classification
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var rule any
	if err := decoder.Decode(&rule); err != nil {
		return nil, fmt.Errorf("decode the rule to render: %w", err)
	}
	if rule, err = t.walk(ctx, "", rule); err != nil {
		return nil, err
	}
	out, err := json.Marshal(rule)
	if err != nil {
		return nil, fmt.Errorf("encode the rendered rule: %w", err)
	}
	// The marks stand for characters JSON does not escape.
	return json.RawMessage(t.literals.Restore(string(out))), nil
}

func (t *Text) walk(ctx context.Context, at string, value any) (any, error) {
	var err error
	switch v := value.(type) {
	case string:
		member := strings.TrimPrefix(at, ".")
		if t.m.Escape == nil {
			return t.render(ctx, member, v, nil)
		}
		return t.render(ctx, member, v, func(value string) string { return t.m.Escape(member, value) })
	case []any:
		for i := range v {
			if v[i], err = t.walk(ctx, at+"["+strconv.Itoa(i)+"]", v[i]); err != nil {
				return nil, err
			}
		}
	case map[string]any:
		for _, member := range slices.Sorted(maps.Keys(v)) {
			if v[member], err = t.walk(ctx, at+"."+member, v[member]); err != nil {
				return nil, err
			}
		}
	}
	return value, nil
}
