package slackapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Bot is an app installed in a workspace: its token, the workspace, its own
// user and bot IDs, and what it may do.
type Bot struct {
	Token, Team, TeamName, User, ID string
	Scopes                          []string
}

// Install adds an installed app. From then on every token that is no
// installed app's is refused, as Slack refuses it; without one the fake
// takes any token.
func (s *Server) Install(b Bot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bots = append(s.bots, b)
}

// Leave takes every app out of the channel id, which stays visible.
func (s *Server) Leave(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.left[id] = true
}

// Say posts text to channel as the person user.
func (s *Server) Say(channel, user, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, _ := json.Marshal(map[string]string{"text": text}) //nolint:errchkjson // strings always encode
	s.messages = append(s.messages, Message{User: user, Channel: channel, Timestamp: s.stamp(), Body: body})
}

// Join has user, a person or an app's own user, join channel, which Slack
// notes among the messages in the user's name.
func (s *Server) Join(channel, user string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.messages = append(s.messages, Message{User: user, Channel: channel, Timestamp: s.stamp(), joined: true})
}

func (s *Server) stamp() string {
	s.next++
	return fmt.Sprintf("1800000000.%06d", s.next)
}

func (s *Server) bot(token string) Bot {
	if i := slices.IndexFunc(s.bots, func(b Bot) bool { return b.Token == token }); i >= 0 {
		return s.bots[i]
	}
	return Bot{Token: token}
}

func (s *Server) identity(w http.ResponseWriter, token string) {
	b := s.bot(token)
	w.Header().Set("X-OAuth-Scopes", strings.Join(b.Scopes, ","))
	reply(w, map[string]any{"ok": true, "team": b.TeamName, "team_id": b.Team, "user": "bot", "user_id": b.User, "bot_id": b.ID})
}

// read answers conversations.history, newest first, or the replies of a
// thread after its first message.
func (s *Server) read(w http.ResponseWriter, body []byte, thread bool) {
	form, _ := url.ParseQuery(string(body)) //nolint:errcheck // a form that is none has no channel
	channel := form.Get("channel")
	if _, ok := s.channels[channel]; !ok {
		refuse(w, "channel_not_found")
		return
	}
	if s.left[channel] {
		refuse(w, "not_in_channel")
		return
	}
	listed := slices.DeleteFunc(slices.Clone(s.messages), func(m Message) bool {
		if thread {
			return m.Channel != channel || m.Timestamp != form.Get("ts") && m.Thread != form.Get("ts")
		}
		return m.Channel != channel || m.Thread != ""
	})
	if thread && len(listed) == 0 {
		refuse(w, "thread_not_found")
		return
	}
	if !thread {
		slices.Reverse(listed)
	}
	from, _ := strconv.Atoi(form.Get("cursor")) //nolint:errcheck // no cursor is the first page
	limit, err := strconv.Atoi(form.Get("limit"))
	if err != nil || limit < 1 {
		limit = 100
	}
	page := listed[min(from, len(listed)):min(from+limit, len(listed))]
	shown := make([]map[string]any, len(page))
	for i, m := range page {
		shown[i] = s.shown(m)
	}
	out := map[string]any{"ok": true, "messages": shown, "has_more": from+limit < len(listed)}
	if from+limit < len(listed) {
		out["response_metadata"] = map[string]string{"next_cursor": strconv.Itoa(from + limit)}
	}
	reply(w, out)
}

// shown is m as Slack shows it: what was sent, without the hash sign of a
// colour, with who sent it and what became of it.
func (s *Server) shown(m Message) map[string]any {
	out := map[string]any{"type": "message", "ts": m.Timestamp}
	replies := 0
	for _, other := range s.messages {
		if other.Channel == m.Channel && other.Thread == m.Timestamp {
			replies++
		}
	}
	switch {
	case replies > 0:
		out["reply_count"], out["thread_ts"] = replies, m.Timestamp
	case m.Thread != "":
		out["thread_ts"] = m.Thread
	}
	if m.gone {
		out["subtype"], out["user"], out["text"] = "tombstone", "USLACKBOT", "This message was deleted."
		return out
	}
	if m.joined {
		out["subtype"], out["user"], out["text"] = "channel_join", m.User, "<@"+m.User+"> has joined the channel"
		return out
	}
	var sent map[string]any
	_ = json.Unmarshal(m.Body, &sent)
	for _, key := range []string{"text", "blocks", "attachments"} {
		if value, ok := sent[key]; ok {
			out[key] = value
		}
	}
	attachments, _ := sent["attachments"].([]any) //nolint:errcheck // a message without any has none
	for _, one := range attachments {
		if a, ok := one.(map[string]any); ok {
			if colour, ok := a["color"].(string); ok {
				a["color"] = strings.TrimPrefix(colour, "#")
			}
		}
	}
	if m.User != "" {
		out["user"] = m.User
		return out
	}
	b := s.bot(m.Token)
	out["user"], out["bot_id"] = b.User, b.ID
	if m.Edits > 0 {
		out["edited"] = map[string]string{"user": b.User, "ts": m.Timestamp}
	}
	return out
}

// remove deletes a message of the bot's own. One whose thread has replies
// stays as a tombstone until the last of them is deleted.
func (s *Server) remove(w http.ResponseWriter, token string, body []byte) {
	form, _ := url.ParseQuery(string(body)) //nolint:errcheck // as above
	i := slices.IndexFunc(s.messages, func(m Message) bool { return m.Channel == form.Get("channel") && m.Timestamp == form.Get("ts") })
	if i < 0 {
		refuse(w, "message_not_found")
		return
	}
	m := s.messages[i]
	if m.Token != token || m.gone {
		refuse(w, "cant_delete_message")
		return
	}
	replied := func(ts string) bool {
		return slices.ContainsFunc(s.messages, func(o Message) bool { return o.Channel == m.Channel && o.Thread == ts })
	}
	if replied(m.Timestamp) {
		s.messages[i].gone = true
	} else {
		s.messages = slices.Delete(s.messages, i, i+1)
		if m.Thread != "" && !replied(m.Thread) {
			s.messages = slices.DeleteFunc(s.messages, func(o Message) bool { return o.gone && o.Timestamp == m.Thread && o.Channel == m.Channel })
		}
	}
	reply(w, map[string]any{"ok": true, "channel": m.Channel, "ts": m.Timestamp})
}
