package events

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/chatlive"
)

// posted is a message of a chat system's channel. Root is the ID of the one it
// replies to.
type posted struct {
	id, root string
	edits    int
	body     json.RawMessage
}

// channels reads the messages of a chat system's channels, by the name a
// scenario gives a channel.
type channels struct {
	w    *harness.World
	read func(ctx context.Context, channel string) ([]posted, error)
}

// before are the IDs of the messages in the run's channel, which earlier
// scenarios left.
func before(ctx context.Context, relay *chatlive.Relay) ([]string, error) {
	all, err := relay.Messages(ctx)
	ids := make([]string, len(all))
	for i, m := range all {
		ids[i] = m.ID
	}
	return ids, err //nolint:wrapcheck // the relay names itself
}

// since are the messages in the run's channel but those of before.
func since(ctx context.Context, relay *chatlive.Relay, before []string) ([]posted, error) {
	all, err := relay.Messages(ctx)
	if err != nil {
		return nil, err //nolint:wrapcheck // as above
	}
	var out []posted
	for _, m := range all {
		if slices.Contains(before, m.ID) {
			continue
		}
		one := posted{id: m.ID, root: m.Thread, body: m.Body}
		if m.Edited {
			one.edits = 1
		}
		out = append(out, one)
	}
	return out, nil
}

// register adds the steps about what is in a channel, which called names, such
// as "the channel".
func (c channels) register(sc *godog.ScenarioContext, called string) {
	kept := map[string]string{}
	harness.ProcessOnly(sc, `^message (\d+) of `+called+` "(\w+)" is kept as "(\w+)"$`, func(ctx context.Context, n int, channel, name string) error {
		m, err := c.message(ctx, n, channel)
		kept[name] = m.id
		return err
	})
	harness.ProcessOnly(sc, `^message (\d+) of `+called+` "(\w+)" is still the message "(\w+)"$`, func(ctx context.Context, n int, channel, name string) error {
		m, err := c.message(ctx, n, channel)
		if err == nil && m.id != kept[name] {
			err = fmt.Errorf("%w: message %d is another than %s", harness.ErrStep, n, name)
		}
		return err
	})
	harness.ProcessOnly(sc, `^`+called+` "(\w+)" eventually has (\d+) messages?$`, func(ctx context.Context, channel string, want int) error {
		return c.eventually(ctx, channel, "as many messages", func(all []posted) bool { return len(all) == want })
	})
	harness.ProcessOnly(sc, `^`+called+` "(\w+)" has (\d+) messages?$`, func(ctx context.Context, channel string, want int) error {
		got, err := c.read(ctx, channel)
		if err == nil && len(got) != want {
			err = fmt.Errorf("%w: the channel has %s", harness.ErrStep, texts(got))
		}
		return err
	})
	harness.ProcessOnly(sc, `^message (\d+) of `+called+` "(\w+)" eventually says "([^"]+)"$`, func(ctx context.Context, n int, channel, text string) error {
		return c.eventually(ctx, channel, text, func(all []posted) bool { return len(all) >= n && strings.Contains(textOf(all[n-1]), text) })
	})
	harness.ProcessOnly(sc, `^message (\d+) of `+called+` "(\w+)" eventually does not say "([^"]+)"$`, func(ctx context.Context, n int, channel, text string) error {
		return c.eventually(ctx, channel, "no more "+text, func(all []posted) bool { return len(all) >= n && !strings.Contains(textOf(all[n-1]), text) })
	})
	harness.ProcessOnly(sc, `^message (\d+) of `+called+` "(\w+)" says:$`, func(ctx context.Context, n int, channel string, lines *godog.Table) error {
		return c.says(ctx, n, channel, lines, true)
	})
	harness.ProcessOnly(sc, `^message (\d+) of `+called+` "(\w+)" does not say:$`, func(ctx context.Context, n int, channel string, lines *godog.Table) error {
		return c.says(ctx, n, channel, lines, false)
	})
	harness.ProcessOnly(sc, `^message (\d+) of `+called+` "(\w+)" replies to message (\d+)$`, func(ctx context.Context, n int, channel string, first int) error {
		all, err := c.read(ctx, channel)
		if err == nil && (len(all) < max(n, first) || all[n-1].root != all[first-1].id) {
			err = fmt.Errorf("%w: the channel has %s", harness.ErrStep, texts(all))
		}
		return err
	})
}

func (c channels) message(ctx context.Context, n int, channel string) (posted, error) {
	all, err := c.read(ctx, channel)
	if err != nil {
		return posted{}, err
	}
	if len(all) < n {
		return posted{}, fmt.Errorf("%w: the channel has %s", harness.ErrStep, texts(all))
	}
	return all[n-1], nil
}

func (c channels) eventually(ctx context.Context, channel, what string, met func([]posted) bool) error {
	var last []posted
	err := deps.Eventually(ctx, what+" in the channel "+channel, func(ctx context.Context) (bool, error) {
		all, err := c.read(ctx, channel)
		if err != nil {
			return false, err
		}
		last = all
		return met(all), nil
	})
	if err != nil {
		return fmt.Errorf("%w; it has %s", err, texts(last))
	}
	return nil
}

func (c channels) says(ctx context.Context, n int, channel string, lines *godog.Table, want bool) error {
	m, err := c.message(ctx, n, channel)
	if err != nil {
		return err
	}
	text := textOf(m)
	for _, row := range lines.Rows {
		if line := c.w.Resolve(row.Cells[0].Value); strings.Contains(text, line) != want {
			return fmt.Errorf("%w: saying %q is %t: %s", harness.ErrStep, line, !want, text)
		}
	}
	return nil
}

func texts(all []posted) string {
	out := make([]string, len(all))
	for i, m := range all {
		out[i] = fmt.Sprintf("%d (%d edits, reply to %q): %s", i+1, m.edits, m.root, textOf(m))
	}
	return strings.Join(out, "\n")
}

// textOf is every string of what was sent, its colour and its buttons'
// names among them, a line each.
func textOf(m posted) string {
	var body any
	if json.Unmarshal(m.body, &body) != nil {
		return string(m.body)
	}
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch v := v.(type) {
		case string:
			out = append(out, v)
		case []any:
			for _, one := range v {
				walk(one)
			}
		case map[string]any:
			for _, one := range v {
				walk(one)
			}
		}
	}
	walk(body)
	slices.Sort(out)
	return strings.Join(out, "\n")
}

// skipped waits until every delivery to sink was skipped for reason.
func skipped(ctx context.Context, w *harness.World, sink, reason string) error {
	return deps.Eventually(ctx, "skipped deliveries to "+sink, func(ctx context.Context) (bool, error) {
		var met bool
		err := w.Row(ctx, `SELECT count(*) > 0 AND bool_and(state = 'skipped' AND reason = $1) FROM event_deliveries WHERE sink = $2`, []any{reason, sink}, &met)
		return met, err
	})
}
