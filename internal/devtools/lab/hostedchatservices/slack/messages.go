package slack

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedchatservices"
	"github.com/weaveplatform/infraweave/test/lab/chatlive"
)

// message is what the run reads of a message of Slack's.
//
//nolint:tagliatelle // Slack's names
type message struct {
	TS       string          `json:"ts"`
	ThreadTS string          `json:"thread_ts"`
	Subtype  string          `json:"subtype"`
	User     string          `json:"user"`
	BotID    string          `json:"bot_id"`
	Replies  int             `json:"reply_count"`
	Edited   json.RawMessage `json:"edited"`
	raw      json.RawMessage
}

// UnmarshalJSON keeps the whole message beside what the run reads of it.
func (m *message) UnmarshalJSON(b []byte) error {
	type plain message
	if err := json.Unmarshal(b, (*plain)(m)); err != nil {
		return fmt.Errorf("decode a message: %w", err)
	}
	m.raw = slices.Clone(b)
	return nil
}

// of reports whether app posted m. Slack's own notes, such as the one that the
// app joined the channel, are in the app's name too, but have a subtype no post
// has, and Slack refuses to delete them.
func (m message) of(app identity) bool {
	posted := m.Subtype == "" || m.Subtype == "bot_message"
	return posted && (app.BotID != "" && m.BotID == app.BotID || app.UserID != "" && m.User == app.UserID)
}

// pages reads every page of method's messages.
func (c client) pages(ctx context.Context, method string, form url.Values) ([]message, error) {
	form.Set("limit", "200")
	var all []message
	for {
		//nolint:tagliatelle // Slack's names
		var page struct {
			Messages []message `json:"messages"`
			Next     struct {
				Cursor string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		if _, err := c.call(ctx, method, form, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Messages...)
		if page.Next.Cursor == "" {
			return all, nil
		}
		form.Set("cursor", page.Next.Cursor)
	}
}

// own are the app's messages in channel, oldest first. The channel's history
// has the messages alone, and each thread's replies are read apart.
func (c client) own(ctx context.Context, channel string, app identity) ([]message, error) {
	history, err := c.pages(ctx, "conversations.history", url.Values{"channel": {channel}})
	if err != nil {
		return nil, err
	}
	all := slices.Clone(history)
	for _, m := range history {
		if m.Replies == 0 {
			continue
		}
		thread, err := c.pages(ctx, "conversations.replies", url.Values{"channel": {channel}, "ts": {m.TS}})
		if refused(err, "thread_not_found") {
			continue
		}
		if err != nil {
			return nil, err
		}
		all = append(all, slices.DeleteFunc(thread, func(r message) bool { return r.TS == m.TS })...)
	}
	all = slices.DeleteFunc(all, func(m message) bool { return !m.of(app) })
	slices.SortFunc(all, func(a, b message) int { return cmp.Compare(a.TS, b.TS) })
	return all, nil
}

func shown(all []message) []chatlive.Message {
	out := make([]chatlive.Message, len(all))
	for i, m := range all {
		out[i] = chatlive.Message{ID: m.TS, Edited: len(m.Edited) > 0, Body: m.raw}
		// Slack also names a thread's first message its own thread.
		if m.ThreadTS != m.TS {
			out[i].Thread = m.ThreadTS
		}
	}
	return out
}

// errRemain is returned for messages that are still there after their
// deletion was accepted.
var errRemain = errors.New("messages of the run's app remain in the channel")

// Clean deletes the app's own messages in the run's channel, newest first, so
// that a thread's replies go before its first message, which Slack would
// otherwise replace with a note. It then reads the channel again.
func (s Service) Clean(ctx context.Context, h hostedchatservices.Host) (int, error) {
	c, channel := s.client(h), strings.TrimSpace(h.Getenv(envChannel))
	var app identity
	if _, err := c.call(ctx, "auth.test", nil, &app); err != nil {
		return 0, err
	}
	found, err := c.own(ctx, channel, app)
	if err != nil || len(found) == 0 {
		return 0, err
	}
	for i, m := range slices.Backward(found) {
		_, err := c.call(ctx, "chat.delete", url.Values{"channel": {channel}, "ts": {m.TS}}, &struct{}{})
		if err != nil && !refused(err, "message_not_found") {
			return len(found) - 1 - i, err
		}
	}
	left, err := c.own(ctx, channel, app)
	if err == nil && len(left) > 0 {
		err = fmt.Errorf("%w: %w: %d", ErrSlack, errRemain, len(left))
	}
	return len(found) - len(left), err
}
