package shipping

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
)

// runChanged is the action of a run's state change.
const runChanged = "run.state_changed"

// Payload is an item as its receivers read it. Roles are those of the stack
// whose run acted, and Timestamp is in milliseconds.
//
// ref: report 19 § "Payload fields"
type Payload struct {
	Account   string          `json:"account"`
	Action    string          `json:"action"`
	Actor     string          `json:"actor"`
	Roles     []string        `json:"actor_roles,omitempty"` //nolint:tagliatelle // the documented name
	Context   Context         `json:"context"`
	Data      json.RawMessage `json:"data"`
	RemoteIP  string          `json:"remoteIP"` //nolint:tagliatelle // the documented name
	Timestamp int64           `json:"timestamp"`
}

// Context is the API operation the caller asked for, if it was one.
type Context struct {
	Mutation string `json:"mutation,omitempty"`
}

// Payloads describes items. Slug names an account, and Roles are the slugs
// of the roles a stack holds.
type Payloads struct {
	Slug  func(context.Context, kernel.AccountID) (string, error)
	Roles func(ctx context.Context, account kernel.AccountID, stack kernel.ULID) ([]string, error)
}

// Of is account's items as their receivers read them.
func (p Payloads) Of(ctx context.Context, account kernel.AccountID, items []Item) ([]Payload, error) {
	slug, err := p.Slug(ctx, account)
	if err != nil {
		return nil, fmt.Errorf("name the account: %w", err)
	}
	out := make([]Payload, 0, len(items))
	for _, item := range items {
		one := Payload{Account: slug, Action: runChanged, Actor: audit.Infraweave, Data: item.Run, Timestamp: item.At.UnixMilli()}
		if e := item.Entry; e != nil {
			one.Action, one.Actor, one.RemoteIP, one.Context.Mutation = e.Action, e.Actor.Username, e.RemoteIP, e.Operation
			if one.Data = e.Body; len(one.Data) == 0 {
				one.Data = json.RawMessage("null")
			}
			if !e.Actor.Stack.IsZero() {
				if one.Roles, err = p.Roles(ctx, account, e.Actor.Stack); err != nil {
					return nil, fmt.Errorf("read the acting stack's roles: %w", err)
				}
			}
		}
		out = append(out, one)
	}
	return out, nil
}

// encode is p without the escapes JSON in HTML needs, as the other webhooks'
// payloads are.
func encode(p Payload) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(p); err != nil {
		return nil, fmt.Errorf("encode the audit entry: %w", err)
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}
