package kernel

import (
	"encoding/json"
	"time"
)

// AuditEntry is one entry of an account's audit trail, the API's
// AuditTrailEntry: who changed what, recorded in the transaction of the
// change, so an entry exists exactly when the change does.
//
// ref: decision 0015
type AuditEntry struct {
	AccountID ULID
	// ID is assigned when the entry is recorded.
	ID    ULID
	Actor AuditActor
	// Action is <resource>.<verb> in snake case, such as stack.create.
	Action string
	// Operation is the ID of the API operation the caller asked for, empty
	// when it was none. Recording sets it.
	Operation string
	EventType string
	// AffectedResource is what the change acted on; RelatedResource, when
	// set, is what it acted through, such as the stack of a run.
	AffectedResource AuditResource
	RelatedResource  *AuditResource
	// Body is the request as JSON, or nil.
	Body         json.RawMessage
	RemoteIP     string
	IdentityULID ULID
	// OwnerLogin is the person behind a personal API key, and SessionID and
	// OAuthScopes are the session that acted and, for an OAuth grant's, its
	// scopes. Recording sets them from the request's principal.
	OwnerLogin  string
	SessionID   ULID
	OAuthScopes []string
	// CreatedAt is set when the entry is recorded, unless the caller set it.
	CreatedAt time.Time
}

// AuditActor is who made an audited change.
type AuditActor struct {
	Username string
	// Run is the administrative run that acted, with username infraweave;
	// the zero ULID otherwise. Stack is the run's stack.
	Run   ULID
	Stack ULID
}

// AuditResource is a resource an audited change touched.
type AuditResource struct {
	// Type is an AuditTrailResourceType, such as STACK.
	Type string
	ID   string
	// Metadata is the type's own fields as JSON, or nil.
	Metadata json.RawMessage
}

// OrganizationAuditEntry is an entry of an organization's own trail: a
// change to the organization with no account, made by an operator, an
// organization admin or the break-glass admin. It is kept apart from every
// account's trail because it is not any account's data.
//
// ref: decision 0015
type OrganizationAuditEntry struct {
	OrganizationID OrganizationID
	// ID is assigned when the entry is recorded.
	ID ULID
	// ActorKind and ActorID are the principal that acted, such as operator
	// and its key's ID.
	ActorKind PrincipalKind
	ActorID   string
	// Action is <resource>.<verb> in snake case, such as
	// organization.create.
	Action           string
	EventType        string
	AffectedResource AuditResource
	// Body is the request as JSON with its write-only fields left out, or
	// nil.
	Body     json.RawMessage
	RemoteIP string
	// CreatedAt is set when the entry is recorded, unless the caller set it.
	CreatedAt time.Time
}
