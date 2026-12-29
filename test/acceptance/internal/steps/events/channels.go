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
	read func(channel string) []posted
}

// register adds the steps about what is in a channel, which called names, such
// as "the channel".
func (c channels) register(sc *godog.ScenarioContext, called string) {
	harness.ProcessOnly(sc, `^`+called+` "(\w+)" eventually has (\d+) messages?$`, func(ctx context.Context, channel string, want int) error {
		return c.eventually(ctx, channel, "as many messages", func(all []posted) bool { return len(all) == want })
	})
	harness.ProcessOnly(sc, `^`+called+` "(\w+)" has (\d+) messages?$`, func(channel string, want int) error {
		if got := c.read(channel); len(got) != want {
			return fmt.Errorf("%w: the channel has %s", harness.ErrStep, texts(got))
		}
		return nil
	})
	harness.ProcessOnly(sc, `^message (\d+) of `+called+` "(\w+)" eventually says "([^"]+)"$`, func(ctx context.Context, n int, channel, text string) error {
		return c.eventually(ctx, channel, text, func(all []posted) bool { return len(all) >= n && strings.Contains(textOf(all[n-1]), text) })
	})
	harness.ProcessOnly(sc, `^message (\d+) of `+called+` "(\w+)" eventually does not say "([^"]+)"$`, func(ctx context.Context, n int, channel, text string) error {
		return c.eventually(ctx, channel, "no more "+text, func(all []posted) bool { return len(all) >= n && !strings.Contains(textOf(all[n-1]), text) })
	})
	harness.ProcessOnly(sc, `^message (\d+) of `+called+` "(\w+)" says:$`, func(n int, channel string, lines *godog.Table) error {
		return c.says(n, channel, lines, true)
	})
	harness.ProcessOnly(sc, `^message (\d+) of `+called+` "(\w+)" does not say:$`, func(n int, channel string, lines *godog.Table) error {
		return c.says(n, channel, lines, false)
	})
	harness.ProcessOnly(sc, `^message (\d+) of `+called+` "(\w+)" replies to message (\d+)$`, func(n int, channel string, first int) error {
		all := c.read(channel)
		if len(all) < max(n, first) || all[n-1].root != all[first-1].id {
			return fmt.Errorf("%w: the channel has %s", harness.ErrStep, texts(all))
		}
		return nil
	})
}

func (c channels) eventually(ctx context.Context, channel, what string, met func([]posted) bool) error {
	err := deps.Eventually(ctx, what+" in the channel "+channel, func(context.Context) (bool, error) { return met(c.read(channel)), nil })
	if err != nil {
		return fmt.Errorf("%w; it has %s", err, texts(c.read(channel)))
	}
	return nil
}

func (c channels) says(n int, channel string, lines *godog.Table, want bool) error {
	all := c.read(channel)
	if len(all) < n {
		return fmt.Errorf("%w: the channel has %s", harness.ErrStep, texts(all))
	}
	text := textOf(all[n-1])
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
