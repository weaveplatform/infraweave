package inputbuilder

import (
	"encoding/json"
	"errors"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/platform/rego"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
)

func chatRequest(system accessapi.ChatSystem) accessapi.LoginRequest {
	r := loginRequest()
	r.Session, r.RemoteIP = accessapi.LoginSession{}, nil
	r.Chat = &accessapi.ChatRequest{
		Account: r.Account, System: system, At: r.At, Command: "/infraweave subscribe infra",
		Channel: accessapi.ChatPlace{ID: "C1", Name: "ops"}, Team: accessapi.ChatPlace{ID: "T1", Name: "One"},
		User: accessapi.ChatUser{
			ID: "U1", DisplayName: "ada", RealName: "Ada", TimeZone: "Europe/London", Admin: new(true), Owner: new(false),
			Enterprise: &accessapi.ChatEnterprise{ID: "W1", EnterpriseID: "E1", EnterpriseName: "Org", Admin: new(true), Teams: []string{"T1"}},
		},
	}
	return r
}

func TestUnitAPolicyDecidesOnTheChatRequest(t *testing.T) {
	engine, err := rego.New(rego.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	for system, member := range map[accessapi.ChatSystem]string{accessapi.Slack: "slack", accessapi.MicrosoftTeams: "teams"} {
		input, err := (Builder{}).BuildLoginInput(t.Context(), chatRequest(system))
		if err != nil {
			t.Fatal(err)
		}
		result, err := engine.Evaluate(t.Context(), rego.Request{Input: input, Policy: rego.Policy{Type: rego.Login, Engine: rego.V1, Body: `package infraweave
chat := input.` + member + `
allow if {
	chat.channel == {"id": "C1", "name": "ops"}
	chat.team == {"id": "T1", "name": "One"}
	chat.command == "/infraweave subscribe infra"
	chat.user == {"id": "U1", "display_name": "ada", "real_name": "Ada", "tz": "Europe/London", "is_admin": true, "is_owner": false,
		"enterprise": {"id": "W1", "enterprise_id": "E1", "enterprise_name": "Org", "is_admin": true, "teams": ["T1"]}}
	input.request == {"timestamp_ns": 1795140000123456789}
	input.spaces[0].id == "legacy"
	count({name | input[name]; name in {"session", "slack", "teams"}}) == 1
}`}})
		if err != nil {
			t.Fatal(err)
		}
		var decision struct {
			Allow bool `json:"allow"`
		}
		if err := json.Unmarshal(result.Decision, &decision); err != nil || !decision.Allow {
			t.Errorf("%s: %s of %s, %v", system, result.Decision, input, err)
		}
	}
}

func TestUnitAnIncompleteChatRequestIsNoInput(t *testing.T) {
	for name, change := range map[string]func(*accessapi.LoginRequest){
		"system":       func(r *accessapi.LoginRequest) { r.Chat.System = "IRC" },
		"person":       func(r *accessapi.LoginRequest) { r.Chat.User.ID = "" },
		"channel":      func(r *accessapi.LoginRequest) { r.Chat.Channel.ID = "" },
		"team":         func(r *accessapi.LoginRequest) { r.Chat.Team.ID = "" },
		"with session": func(r *accessapi.LoginRequest) { r.Session.Login = "ada" },
	} {
		r := chatRequest(accessapi.Slack)
		change(&r)
		if raw, err := (Builder{}).BuildLoginInput(t.Context(), r); !errors.Is(err, policyapi.ErrInput) {
			t.Errorf("%s: %s, %v", name, raw, err)
		}
	}
}
