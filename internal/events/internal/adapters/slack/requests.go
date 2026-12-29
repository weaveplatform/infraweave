package slack

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"strings"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/chatting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/runmessage"
)

// Requests takes the commands and buttons Slack sent; *chatting.Service is
// one.
type Requests interface {
	Receive(ctx context.Context, app, digest string, r chatting.Request) (string, error)
}

// verbs are what the buttons ask for.
var verbs = map[string]chatting.Verb{
	runmessage.Confirm: chatting.Confirm, runmessage.Discard: chatting.Discard, runmessage.ShowChanges: chatting.Show, runmessage.HideChanges: chatting.Hide,
}

// interactive handles a command, or a button, which comes as JSON in the
// form's payload.
//
// ref: https://docs.slack.dev/interactivity/implementing-slash-commands
// ref: https://docs.slack.dev/reference/interaction-payloads/block_actions-payload
func (v *Receiver) interactive(ctx context.Context, app connecting.App, body []byte) (string, error) {
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return "", errBody
	}
	read := command
	if form.Has("payload") {
		read = pressed
	}
	r, address, err := read(form)
	if err != nil || r.Verb == "" {
		return "", err
	}
	r.Chat.System = accessapi.Slack
	if r.Verb != chatting.Help {
		if r.Chat.Team.ID == "" || r.Chat.Channel.ID == "" || r.Chat.User.ID == "" {
			return "", errBody
		}
		if r.Address, err = v.d.Hosts.answers(address); err != nil {
			return "", err
		}
	}
	// Slack names each command and press in its body, so a copy of the body
	// is a copy of the request.
	digest := sha256.Sum256(body)
	answer, err := v.d.Requests.Receive(ctx, app.ID, hex.EncodeToString(digest[:]), r)
	return escape(answer), err //nolint:wrapcheck // the service names the step
}

func command(form url.Values) (chatting.Request, string, error) {
	r := chatting.Request{Chat: accessapi.ChatRequest{
		Command: strings.TrimSpace(form.Get("command") + " " + form.Get("text")),
		Channel: accessapi.ChatPlace{ID: form.Get("channel_id"), Name: form.Get("channel_name")},
		Team:    accessapi.ChatPlace{ID: form.Get("team_id"), Name: form.Get("team_domain")},
		User:    accessapi.ChatUser{ID: form.Get("user_id"), DisplayName: form.Get("user_name")},
	}}
	if r.Verb, r.Subject = chatting.Command(form.Get("text")); r.Verb == chatting.Help {
		r.Chat.Command = connecting.Command
	}
	return r, form.Get("response_url"), nil
}

// pressed is what a button asks for, nothing for one that is not a run
// message's.
func pressed(form url.Values) (chatting.Request, string, error) {
	type place struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Domain string `json:"domain"`
	}
	//nolint:tagliatelle // Slack's names
	var in struct {
		Type    string `json:"type"`
		Team    place  `json:"team"`
		Channel place  `json:"channel"`
		User    struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		} `json:"user"`
		Message struct {
			TS string `json:"ts"`
		} `json:"message"`
		ResponseURL string `json:"response_url"`
		Actions     []struct {
			ID    string `json:"action_id"`
			Value string `json:"value"`
		} `json:"actions"`
	}
	if err := json.Unmarshal([]byte(form.Get("payload")), &in); err != nil {
		return chatting.Request{}, "", errBody
	}
	if in.Type != "block_actions" || len(in.Actions) != 1 {
		return chatting.Request{}, "", nil
	}
	button := in.Actions[0]
	return chatting.Request{Verb: verbs[button.ID], Subject: button.Value, Message: in.Message.TS, Chat: accessapi.ChatRequest{
		Command: button.ID, Channel: accessapi.ChatPlace{ID: in.Channel.ID, Name: in.Channel.Name},
		Team: accessapi.ChatPlace{ID: in.Team.ID, Name: in.Team.Domain}, User: accessapi.ChatUser{ID: in.User.ID, DisplayName: in.User.Username},
	}}, in.ResponseURL, nil
}

// answers is the path of address, which must be on a host that takes
// answers. Only the path is kept, so that what a request says never chooses
// the host that is called.
func (h Hosts) answers(address string) (string, error) {
	for _, host := range h {
		if path, ok := strings.CutPrefix(address, strings.TrimSuffix(host.Answers, "/")+"/"); ok && host.Answers != "" && path != "" {
			return "/" + path, nil
		}
	}
	return "", errBody
}
