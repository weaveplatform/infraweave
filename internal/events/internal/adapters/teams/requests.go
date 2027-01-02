package teams

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/chatting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Requests takes the commands and buttons Teams sent; *chatting.Service is one.
type Requests interface {
	Receive(ctx context.Context, app, digest string, r chatting.Request) (string, error)
	Press(ctx context.Context, app, digest string, r chatting.Request) (chatting.Pressed, error)
}

// Runs show a person the run whose button they pressed; *posting.Service is
// one.
type Runs interface {
	Look(ctx context.Context, account kernel.AccountID, channel string, run kernel.ULID) (posting.Content, error)
}

// execute is the name of what Teams sends for a button.
//
// ref: https://learn.microsoft.com/en-us/adaptive-cards/authoring-cards/universal-action-model#request-format
const execute = "adaptiveCard/action"

// asked is what a asks for, by whom and where. The person is the one Teams
// says sent it, whatever the text or the button holds.
func (a activity) asked(command string) (chatting.Request, error) {
	if a.From.Entra == "" || a.channel() == "" {
		return chatting.Request{}, errBody
	}
	return chatting.Request{
		Address: whereabouts{Channel: a.channel(), Root: a.thread(), Person: a.From.ID}.address(),
		Chat: accessapi.ChatRequest{
			System: accessapi.MicrosoftTeams, Command: command, Channel: accessapi.ChatPlace(place{ID: a.channel(), Name: a.Data.Channel.Name}),
			Team: accessapi.ChatPlace(a.Data.Team), User: accessapi.ChatUser{ID: strings.ToLower(a.From.Entra), DisplayName: a.From.Name},
		},
	}, nil
}

// digest names a among all that is sent to app. Teams gives each message and
// press an ID within its conversation, and sends one that was not answered
// again.
func (a activity) digest(app string, body []byte) string {
	named := body
	if a.ID != "" {
		named, _ = json.Marshal([]string{app, a.Type, a.Conversation.ID, a.ID}) //nolint:errchkjson // strings always encode
	}
	sum := sha256.Sum256(named)
	return hex.EncodeToString(sum[:])
}

// command does what somebody asks the bot for in a connected team.
func (v *Receiver) command(ctx context.Context, app joining.App, address string, a activity, body []byte) error {
	text := a.said()
	r, err := a.asked(joining.Mention + " " + text)
	if err != nil {
		return err
	}
	if r.Verb, r.Subject = chatting.Command(text); r.Verb == chatting.Help {
		r.Chat.Command = joining.Mention
	}
	says, err := v.d.Requests.Receive(ctx, app.ID, a.digest(app.ID, body), r)
	if err != nil || says == "" {
		return err //nolint:wrapcheck // the service names the step
	}
	return v.d.Chat.client.answer(ctx, app, address, whereabouts{Channel: a.channel(), Root: a.thread(), Person: a.From.ID}, chatting.Answer{Text: says})
}

// response is what a press is answered with: a card in place of the one it is
// on, or a text for the person.
//
// ref: https://learn.microsoft.com/en-us/adaptive-cards/authoring-cards/universal-action-model#response-format
type response struct {
	Status int    `json:"statusCode"`
	Type   string `json:"type"`
	Value  any    `json:"value"`
}

const textType = "application/vnd.microsoft.activity.message"

// looking bounds how long the card of a press is made. The press is done by
// then, and Teams waits for its answer.
const looking = 3 * time.Second

// press does what a button asks for.
func (v *Receiver) press(ctx context.Context, app joining.App, a activity, body []byte) (*response, error) {
	var in struct {
		Action struct {
			Verb string `json:"verb"`
			Data data   `json:"data"`
		} `json:"action"`
	}
	if json.Unmarshal(a.Value, &in) != nil {
		return nil, errBody
	}
	r, err := a.asked(in.Action.Verb)
	if err != nil {
		return nil, err
	}
	r.Verb, r.Subject, r.Proof, r.Message = chatting.Buttons[in.Action.Verb], in.Action.Data.Run, in.Action.Data.Proof, a.ReplyTo
	out, err := v.d.Requests.Press(ctx, app.ID, a.digest(app.ID, body), r)
	if err != nil {
		return nil, err //nolint:wrapcheck // the service names the step
	}
	if out.Answer.Text != "" {
		return &response{Status: http.StatusOK, Type: textType, Value: out.Answer.Text}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, looking)
	defer cancel()
	shown, err := v.look(ctx, out, a.channel())
	if err != nil {
		v.d.Log.WarnContext(ctx, "a run could not be shown to who pressed its button", "account", out.Account, "run", out.Run, "error", err)
		return &response{Status: http.StatusOK, Type: textType, Value: "Done."}, nil
	}
	return &response{Status: http.StatusOK, Type: cardType, Value: shown}, nil
}

func (v *Receiver) look(ctx context.Context, p chatting.Pressed, channel string) (card, error) {
	c, err := v.d.Runs.Look(ctx, p.Account, channel, p.Run)
	if err != nil {
		return card{}, err //nolint:wrapcheck // the service names the read
	}
	app, address, err := v.d.Chat.reach(ctx, p.Account, channel)
	if err != nil {
		return card{}, err
	}
	m, err := v.d.Chat.lay(about(ctx, p.Account), app, address, posting.Destination{Account: p.Account, Channel: channel}, c)
	if err != nil {
		return card{}, err
	}
	return m.Attachments[0].Content, nil
}

// thread is the message that the thread a was sent in starts with, "" when it
// names none.
func (a activity) thread() string {
	_, named, _ := strings.Cut(a.Conversation.ID, threaded)
	if a.Type != "message" {
		return cmp.Or(a.Data.ReplyChain.ID, named, a.ReplyTo)
	}
	return cmp.Or(a.Data.ReplyChain.ID, named, a.ID)
}
