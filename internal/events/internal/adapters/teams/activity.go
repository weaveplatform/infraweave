package teams

import (
	"cmp"
	"encoding/json"
	"html"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
)

type (
	place struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	person struct {
		ID     string `json:"id"`
		Entra  string `json:"aadObjectId"`
		Name   string `json:"name"`
		Tenant string `json:"tenantId"`
	}
	// activity is what Teams sends, as far as it is read.
	//
	// ref: https://learn.microsoft.com/en-us/azure/bot-service/rest-api/bot-framework-rest-connector-api-reference#activity-object
	activity struct {
		Type         string    `json:"type"`
		Action       string    `json:"action"`
		ID           string    `json:"id"`
		At           time.Time `json:"timestamp"`
		Service      string    `json:"channelId"`
		Address      string    `json:"serviceUrl"`
		From         person    `json:"from"`
		Bot          person    `json:"recipient"`
		Conversation struct {
			ID     string `json:"id"`
			Tenant string `json:"tenantId"`
		} `json:"conversation"`
		Data struct {
			Team       place  `json:"team"`
			Channel    place  `json:"channel"`
			Event      string `json:"eventType"`
			Tenant     place  `json:"tenant"`
			ReplyChain place  `json:"replyChain"`
		} `json:"channelData"`
		Added   []person `json:"membersAdded"`
		Removed []person `json:"membersRemoved"`
		Text    string   `json:"text"`
		// Name and Value are of what a client asks for, such as a pressed
		// button, and ReplyTo is the message the button is on.
		Name     string          `json:"name"`
		Value    json.RawMessage `json:"value"`
		ReplyTo  string          `json:"replyToId"`
		Entities []struct {
			Type      string `json:"type"`
			Text      string `json:"text"`
			Mentioned person `json:"mentioned"`
		} `json:"entities"`
	}
)

// of reports whether a belongs to tenant. Teams names the tenant twice, and
// neither may be another one's.
func (a activity) of(tenant string) bool {
	named := false
	for _, id := range []string{a.Data.Tenant.ID, a.Conversation.Tenant} {
		if id == "" {
			continue
		}
		if !strings.EqualFold(id, tenant) {
			return false
		}
		named = true
	}
	return named
}

func (a activity) about(members []person) bool {
	return a.Bot.ID != "" && slices.ContainsFunc(members, func(p person) bool { return p.ID == a.Bot.ID })
}

// happened is what a tells of its team, "" for what a bot has no use for.
//
// ref: https://learn.microsoft.com/en-us/microsoftteams/platform/bots/how-to/conversations/subscribe-to-conversation-events
// ref: https://learn.microsoft.com/en-us/microsoftteams/platform/bots/agent-activity-handler-reference
func (a activity) happened() joining.Kind {
	switch a.Type {
	case "message":
		if a.about(a.mentioned()) {
			return joining.Said
		}
	case "conversationUpdate":
		switch {
		case a.about(a.Added):
			return joining.Added
		case a.about(a.Removed):
			return a.left()
		}
		return changes[a.Data.Event]
	// The removal of the app is told in this way alone. Its addition is told as
	// that of a member as well, which is the one that counts.
	case "installationUpdate":
		if a.Action == "remove" || a.Action == "remove-upgrade" {
			return a.left()
		}
	}
	return ""
}

// left is what the bot was taken out of: the team, or one shared or private
// channel of a team it stays in. The team's own conversation has the team's ID.
func (a activity) left() joining.Kind {
	if a.Data.Channel.ID != "" && a.Data.Channel.ID != a.Data.Team.ID && a.Conversation.ID != a.Data.Team.ID {
		return joining.ChannelDeleted
	}
	return joining.Removed
}

var changes = map[string]joining.Kind{
	"teamRenamed": joining.Renamed, "teamHardDeleted": joining.Removed, "channelDeleted": joining.ChannelDeleted,
	"channelCreated": joining.ChannelSet, "channelRenamed": joining.ChannelSet, "channelRestored": joining.ChannelSet,
}

func (a activity) mentioned() []person {
	var out []person
	for _, e := range a.Entities {
		if e.Type == "mention" {
			out = append(out, e.Mentioned)
		}
	}
	return out
}

var (
	tag     = regexp.MustCompile(`</?[a-zA-Z][^<>]*>`)
	mention = regexp.MustCompile(`(?is)<at[^<>]*>.*?</at>`)
)

// said is the text of a without the mentions of the bot and without formatting,
// which Teams sends as HTML or Markdown around the words. No command, slug or
// code starts or ends with one of the characters that is cut off a word.
func (a activity) said() string {
	text := a.Text
	for _, e := range a.Entities {
		if e.Type != "mention" || e.Mentioned.ID != a.Bot.ID {
			continue
		}
		if e.Text != "" && strings.Contains(text, e.Text) {
			text = strings.ReplaceAll(text, e.Text, " ")
		} else if at := mention.FindStringIndex(text); at != nil {
			text = text[:at[0]] + " " + text[at[1]:]
		}
	}
	words := strings.Fields(html.UnescapeString(tag.ReplaceAllString(text, " ")))
	for i, w := range words {
		words[i] = strings.Trim(w, "*_~`")
	}
	return strings.Join(slices.DeleteFunc(words, func(w string) bool { return w == "" }), " ")
}

// threaded is what follows a channel's ID, before the ID of a message, in the
// name of the thread that the message starts.
const threaded = ";messageid="

// root is the message that a's thread starts with, "" for what is no message.
func (a activity) root() string {
	if a.Type != "message" {
		return ""
	}
	return a.thread()
}

// channel is where a was sent: a channel, or the team's first one, whose ID is
// the team's.
func (a activity) channel() string { return cmp.Or(a.Data.Channel.ID, a.Data.Team.ID) }

// event is a as the joining core takes it. address is the one its token names.
func (a activity) event(kind joining.Kind, address string, now time.Time) joining.Event {
	if a.At.IsZero() {
		a.At = now
	}
	e := joining.Event{
		Kind: kind, Team: a.Data.Team.ID, TeamName: a.Data.Team.Name, Channel: joining.Channel(a.Data.Channel), Address: address, User: a.From.Entra, At: a.At,
	}
	if kind == joining.ChannelSet {
		e.Channel.Name = cmp.Or(e.Channel.Name, first)
	}
	if kind == joining.Said {
		e.Text = a.said()
	}
	return e
}
