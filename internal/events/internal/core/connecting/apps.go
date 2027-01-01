package connecting

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
)

// The routes Slack and the browser it sends back reach, beside the API.
// InboundPattern takes commands, buttons and events; its parameter names the
// app, so that the secret to check a request with is known before the
// request is read.
const (
	InboundPattern  = "/webhooks/slack/{appConfigId}"
	CallbackPattern = "/slack_oauth"
)

func inbound(id string) string { return strings.Replace(InboundPattern, "{appConfigId}", id, 1) }

// Command is the slash command an app gives a workspace.
const Command = "/infraweave"

// Scopes are what an app may do in a workspace.
//
// ref: report 19 § 4
var Scopes = []string{
	"channels:read", "chat:write", "chat:write.public", "commands", "links:write", "team:read", "users:read",
}

// The events that end a connection.
const (
	AppUninstalled = "app_uninstalled"
	TokensRevoked  = "tokens_revoked"
)

type (
	object = map[string]any
	list   = []any
)

// Manifest is what Slack makes account's own app from. The ID in its
// addresses is the account's from then on, so an app made from a manifest
// that was read before its credentials were entered works once they are.
func (s *Service) Manifest(ctx context.Context, account kernel.AccountID) (string, error) {
	id, err := s.own.ID(ctx, account)
	if err != nil {
		return "", err
	}
	address := s.d.Public + inbound(id.String())
	out, err := json.MarshalIndent(object{
		"display_information": object{"name": "infraweave"},
		"features": object{
			"bot_user": object{"display_name": "infraweave", "always_online": true},
			"slash_commands": list{object{
				"command": Command, "url": address, "description": "Follow and trigger the runs of infraweave's stacks",
				"usage_hint": "subscribe, unsubscribe, trigger or help", "should_escape": false,
			}},
		},
		"oauth_config": object{"redirect_urls": list{s.redirect()}, "scopes": object{"bot": Scopes}},
		"settings": object{
			"event_subscriptions": object{"request_url": address, "bot_events": list{AppUninstalled, TokensRevoked}},
			"interactivity":       object{"is_enabled": true, "request_url": address},
			"org_deploy_enabled":  false, "socket_mode_enabled": false, "token_rotation_enabled": false,
		},
	}, "", "  ")
	if err != nil {
		return "", fmt.Errorf("encode the Slack app manifest: %w", err)
	}
	return string(out), nil
}

// Input is an app's credentials as an admin enters them.
type Input struct{ ClientID, ClientSecret, SigningSecret string }

func (in Input) check() error {
	var errs []kernel.FieldError
	for _, f := range []struct{ pointer, value string }{
		{"/clientId", in.ClientID}, {"/clientSecret", in.ClientSecret}, {"/signingSecret", in.SigningSecret},
	} {
		if strings.TrimSpace(f.value) == "" {
			errs = append(errs, kernel.FieldError{Pointer: f.pointer, Reason: kernel.ReasonRequired, Message: f.pointer[1:] + " must not be empty"})
		}
	}
	if len(errs) == 0 && webhooks.ShortSecret([]byte(strings.TrimSpace(in.SigningSecret))) {
		errs = append(errs, kernel.FieldError{
			Pointer: "/signingSecret", Reason: kernel.ReasonFormat,
			Message: fmt.Sprintf("signingSecret must hold at least %d bytes in FIPS 140-3 mode", webhooks.MinFIPSSecret),
		})
	}
	if len(errs) == 0 {
		return nil
	}
	return &kernel.Invalid{Detail: "The Slack app is refused.", Errors: errs}
}

// SetApp enters the account's own app, which replaces the installation's for
// it.
func (s *Service) SetApp(ctx context.Context, p kernel.Principal, in Input) (Config, error) {
	if err := in.check(); err != nil {
		return Config{}, err
	}
	credentials := Credentials{
		ClientID:      strings.TrimSpace(in.ClientID),
		ClientSecret:  crypt.NewValue([]byte(strings.TrimSpace(in.ClientSecret))),
		SigningSecret: crypt.NewValue([]byte(strings.TrimSpace(in.SigningSecret))),
	}
	if err := s.own.Set(ctx, p, credentials.ClientID, credentials); err != nil {
		return Config{}, err
	}
	return s.Config(ctx, p.AccountID)
}

// DeleteApp forgets the account's own app and the workspace connected with
// it, and answers the app the account uses from now on.
func (s *Service) DeleteApp(ctx context.Context, p kernel.Principal) (Config, error) {
	if err := s.own.Delete(ctx, p); err != nil {
		return Config{}, err
	}
	return s.Config(ctx, p.AccountID)
}

// ResourceType is the audit trail's type of a chat system's app and of what
// is connected with it.
const ResourceType = "EXTERNAL_INTEGRATION"

// Entry is the audit entry of what p did to the app or connection id, which
// people know as name.
func Entry(p kernel.Principal, action, event, id, name string) kernel.AuditEntry {
	metadata, _ := json.Marshal(map[string]string{"id": id, "name": name}) //nolint:errchkjson // strings always encode
	return kernel.AuditEntry{
		AccountID: p.AccountID.ULID, Actor: audit.ActorOf(p), Action: action, EventType: event,
		AffectedResource: kernel.AuditResource{Type: ResourceType, ID: id, Metadata: metadata},
	}
}
