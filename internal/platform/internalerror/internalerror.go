package internalerror

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
)

// Kind is the outbox kind of an internal error and Version the version of
// its document's schema.
//
// ref: decision 0015 § "One event model"
const (
	Kind    = "internal_error"
	Version = 1
)

// Severity is how grave an internal error is, in the words a notification
// policy reads.
type Severity string

// The severities.
const (
	Info    Severity = "INFO"
	Warning Severity = "WARNING"
	Error   Severity = "ERROR"
)

// Cause is what was at work when the error happened. It decides who hears
// of it.
type Cause string

// The causes.
const (
	// Integration is a call to another system infraweave makes for itself:
	// a VCS or a cloud.
	Integration Cause = "integration"
	// Policy is a policy evaluation other than a notification policy's.
	Policy Cause = "policy"
	// Delivery is the sending of a notification.
	Delivery Cause = "delivery"
	// NotificationPolicy is a notification policy's own evaluation.
	NotificationPolicy Cause = "notification_policy"
)

// InboxOnly reports whether an error of cause c is kept from notification
// policies. Such an error comes from routing or sending a notification, so
// routing it again would cause the next one without end.
//
// ref: decision 0015 § "One event model"
func (c Cause) InboxOnly() bool { return c == Delivery || c == NotificationPolicy }

// Component is what the error concerns. Its space decides which
// notification policies read the error.
type Component struct {
	Kind string      `json:"kind"`
	ID   kernel.ULID `json:"id"`
}

// The kinds of component. Account is for an error that concerns none of
// the others. Slack and Teams integrations have their account's ID.
const (
	Account          = "account"
	Stack            = "stack"
	Module           = "module"
	WorkerPool       = "worker_pool"
	AWSIntegration   = "aws_integration"
	AzureIntegration = "azure_integration"
	VCSIntegration   = "vcs_integration"
	SlackIntegration = "slack_integration"
	TeamsIntegration = "teams_integration"
	PolicyComponent  = "policy"
)

// Document is an internal error's event document. Error, Message and
// Severity are what a notification policy reads. Code tells one kind of
// failure from another and stays the same when the text changes. Message
// may hold another system's words and never a credential.
type Document struct {
	Error      string       `json:"error"`
	Message    string       `json:"message"`
	Severity   Severity     `json:"severity"`
	Code       string       `json:"code"`
	Component  Component    `json:"component"`
	Cause      Cause        `json:"cause"`
	Run        *kernel.ULID `json:"run,omitempty"`
	Evaluation *kernel.ULID `json:"evaluation,omitempty"`
}

// Schema is the JSON Schema of Version's documents.
var Schema = []byte(`{
	"type": "object", "additionalProperties": false,
	"required": ["error", "message", "severity", "code", "component", "cause"],
	"properties": {
		"error": {"type": "string", "minLength": 1},
		"message": {"type": "string"},
		"severity": {"enum": ["INFO", "WARNING", "ERROR"]},
		"code": {"type": "string", "minLength": 1},
		"component": {
			"type": "object", "additionalProperties": false, "required": ["kind", "id"],
			"properties": {
				"kind": {"enum": ["account", "stack", "module", "worker_pool", "aws_integration", "azure_integration", "vcs_integration",
					"slack_integration", "teams_integration", "policy"]},
				"id": {"type": "string", "minLength": 26, "maxLength": 26}
			}
		},
		"cause": {"enum": ["integration", "policy", "delivery", "notification_policy"]},
		"run": {"type": "string", "minLength": 26, "maxLength": 26},
		"evaluation": {"type": "string", "minLength": 26, "maxLength": 26}
	}
}`)

// Register adds the kind to kinds.
func Register(kinds *outbox.Kinds) error {
	return kinds.Register(Kind, Version, Schema) //nolint:wrapcheck // names the kind
}

// Outbox appends events; *outbox.Outbox is one.
type Outbox interface {
	Append(ctx context.Context, ev outbox.Event) (outbox.Event, error)
}

// Report is one internal error of an account. Space is the component's,
// and the zero Space means the reporter does not know it. At is when the
// error happened, now when zero.
type Report struct {
	Account kernel.AccountID
	Space   kernel.ULID
	At      time.Time
	Document
}

// ErrNoOutbox is a report with nowhere to go, which would otherwise be
// lost in silence.
var ErrNoOutbox = errors.New("internal error: no outbox")

// Append appends r to events in the transaction ctx carries. A zero
// component is the account, and a zero severity Error.
func Append(ctx context.Context, events Outbox, r Report) error {
	if events == nil {
		return ErrNoOutbox
	}
	if r.Component.Kind == "" {
		r.Component = Component{Kind: Account, ID: r.Account.ULID}
	}
	if r.Severity == "" {
		r.Severity = Error
	}
	doc, err := json.Marshal(r.Document)
	if err != nil {
		return fmt.Errorf("encode internal error %s: %w", r.Code, err)
	}
	ev := outbox.Event{
		Account: r.Account.ULID, Kind: Kind, SchemaVersion: Version,
		Subject:  outbox.Subject{Kind: r.Component.Kind, ID: r.Component.ID.String()},
		Sequence: 1, OccurredAt: r.At, Document: doc,
	}
	if !r.Space.IsZero() {
		ev.Space = r.Space.String()
	}
	if _, err := events.Append(ctx, ev); err != nil {
		return fmt.Errorf("report internal error %s: %w", r.Code, err)
	}
	return nil
}
