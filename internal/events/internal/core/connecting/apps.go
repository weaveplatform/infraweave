package connecting

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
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
	var id kernel.ULID
	err := s.d.Atomic(ctx, func(ctx context.Context) error {
		var err error
		id, err = s.d.Store.AppID(ctx, account, kernel.NewULID())
		return err //nolint:wrapcheck // the store names the write
	})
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
// it. A workspace connected with another app than in's is forgotten: the
// secrets of the new one check nothing that the old one sends.
func (s *Service) SetApp(ctx context.Context, p kernel.Principal, in Input) (Config, error) {
	if err := in.check(); err != nil {
		return Config{}, err
	}
	credentials := Credentials{
		ClientID:      strings.TrimSpace(in.ClientID),
		ClientSecret:  crypt.NewValue([]byte(strings.TrimSpace(in.ClientSecret))),
		SigningSecret: crypt.NewValue([]byte(strings.TrimSpace(in.SigningSecret))),
	}
	err := s.d.Atomic(ctx, func(ctx context.Context) error {
		id, err := s.d.Store.AppID(ctx, p.AccountID, kernel.NewULID())
		if err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		before, had, err := s.d.Store.OwnApp(ctx, p.AccountID)
		if err != nil {
			return err //nolint:wrapcheck // as above
		}
		if had && before.ClientID != credentials.ClientID {
			if err := s.d.Store.DisconnectOwn(ctx, p.AccountID, before.ID); err != nil {
				return err //nolint:wrapcheck // as above
			}
		}
		if err := s.d.Store.SetApp(ctx, p.AccountID, credentials); err != nil {
			return err //nolint:wrapcheck // as above
		}
		return s.audit(ctx, p, "slack_app_config.set", "UPDATE", id.String(), credentials.ClientID)
	})
	if err != nil {
		return Config{}, err
	}
	return s.Config(ctx, p.AccountID)
}

// DeleteApp forgets the account's own app and the workspace connected with
// it, and answers the app the account uses from now on.
func (s *Service) DeleteApp(ctx context.Context, p kernel.Principal) (Config, error) {
	err := s.d.Atomic(ctx, func(ctx context.Context) error {
		own, ok, err := s.d.Store.OwnApp(ctx, p.AccountID)
		if err != nil {
			return err //nolint:wrapcheck // the store names the read
		}
		if !ok {
			return ErrNoApp
		}
		if err := s.d.Store.DisconnectOwn(ctx, p.AccountID, own.ID); err != nil {
			return err //nolint:wrapcheck // as above
		}
		if err := s.d.Store.ClearApp(ctx, p.AccountID); err != nil {
			return err //nolint:wrapcheck // as above
		}
		return s.audit(ctx, p, "slack_app_config.delete", "DELETE", own.ID, own.ClientID)
	})
	if err != nil {
		return Config{}, err
	}
	return s.Config(ctx, p.AccountID)
}

// ResourceType is the audit trail's type of the Slack app and its
// connection.
const ResourceType = "EXTERNAL_INTEGRATION"

func (s *Service) audit(ctx context.Context, p kernel.Principal, action, event, id, name string) error {
	metadata, _ := json.Marshal(map[string]string{"id": id, "name": name}) //nolint:errchkjson // strings always encode
	//nolint:wrapcheck // the store names the write
	return s.d.Store.Audit(ctx, kernel.AuditEntry{
		AccountID: p.AccountID.ULID, Actor: webhooks.ActorOf(p), Action: action, EventType: event,
		AffectedResource: kernel.AuditResource{Type: ResourceType, ID: id, Metadata: metadata},
	})
}
