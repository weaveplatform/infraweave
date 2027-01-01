package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"unicode"
	"unicode/utf8"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

type (
	requestKey struct{}
	detailsKey struct{}
)

// request is what a caller asked for, as far as its entry says.
type request struct {
	operation string
	action    string
	body      any
	remoteIP  string
}

// WithRequest puts a request on ctx for the entries recorded under it: the
// name of its operation, its decoded body, nil for none, and its address.
func WithRequest(ctx context.Context, operation string, body any, remoteIP string) context.Context {
	return context.WithValue(ctx, requestKey{}, request{operation: operation, action: operations[operation], body: body, remoteIP: remoteIP})
}

// WithDetails adds fields to the body of every entry recorded under ctx, for
// a caller that isn't a request of the API.
func WithDetails(ctx context.Context, fields map[string]string) context.Context {
	all := map[string]string{}
	maps.Copy(all, Details(ctx))
	maps.Copy(all, fields)
	return context.WithValue(ctx, detailsKey{}, all)
}

// Details are the fields WithDetails put on ctx.
func Details(ctx context.Context) map[string]string {
	fields, _ := ctx.Value(detailsKey{}).(map[string]string)
	return fields
}

// complete fills in what e leaves out and ctx knows.
func complete(ctx context.Context, e *kernel.AuditEntry) error {
	r, _ := ctx.Value(requestKey{}).(request)
	if e.RemoteIP == "" {
		e.RemoteIP = r.remoteIP
	}
	if p, ok := kernel.PrincipalFrom(ctx); ok && p.AccountID.ULID == e.AccountID && ActorOf(p) == e.Actor {
		e.SessionID = p.SessionID
		if len(p.Scopes) > 0 {
			e.OAuthScopes = p.Scopes
		}
		// Only a personal key's session has a member.
		if p.Kind == kernel.PrincipalAPIKey && !p.MemberID.IsZero() {
			e.OwnerLogin = p.Login
		}
	}
	if r.action == e.Action && r.operation != "" {
		// The strict server spells an operation's ID with a capital.
		first, size := utf8.DecodeRuneInString(r.operation)
		e.Operation = string(unicode.ToLower(first)) + r.operation[size:]
	}
	// The secrets of a body are known by its action, so another action's
	// entry, which wouldn't hide them, never gets it.
	if len(e.Body) == 0 && r.body != nil && r.action == e.Action {
		b, err := json.Marshal(r.body)
		if err != nil {
			return fmt.Errorf("%w: body of %s: %w", ErrEntry, e.Action, err)
		}
		e.Body = b
	}
	fields := Details(ctx)
	if len(fields) == 0 {
		return nil
	}
	body := map[string]json.RawMessage{}
	if len(e.Body) > 0 {
		if err := json.Unmarshal(e.Body, &body); err != nil {
			return fmt.Errorf("%w: body of %s: %w", ErrEntry, e.Action, err)
		}
	}
	for k, v := range fields {
		// A string always marshals, and so does a map of what was JSON.
		body[k], _ = json.Marshal(v)
	}
	e.Body, _ = json.Marshal(body)
	return nil
}
