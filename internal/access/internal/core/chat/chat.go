package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/authz"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/binding"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
)

// The audit actions this service records on the account's trail.
const (
	ActionCreate = audit.ManagedUserGroupIntegrationCreate
	ActionUpdate = audit.ManagedUserGroupIntegrationUpdate
	ActionDelete = audit.ManagedUserGroupIntegrationDelete
	// ResourceGrant is the audit resource type of a grant.
	ResourceGrant = "MANAGED_USER_GROUP_INTEGRATION"
)

// ErrTaken refuses a second grant for a channel; a *Taken names its system.
var ErrTaken = errors.New("the channel has a grant")

// Taken is ErrTaken with the words the API answers.
type Taken struct{ System accessapi.ChatSystem }

func (e *Taken) Error() string {
	return fmt.Sprintf("integration for this %s channel ID already exists", words[e.System])
}

func (e *Taken) Unwrap() error { return ErrTaken }

var words = map[accessapi.ChatSystem]string{accessapi.Slack: "slack", accessapi.MicrosoftTeams: "teams"}

// Grant is one channel's grant. Its ID is the actor of its bindings, which
// are what it allows. Version is raised by every change of it.
type Grant struct {
	Account   kernel.AccountID
	ID        kernel.ULID
	Name      string
	System    accessapi.ChatSystem
	Channel   string
	CreatedAt time.Time
	Version   int64
}

// Input is a grant as a caller writes it. Exactly the channel that fits the
// grant's system is named.
type Input struct {
	Name                       string
	SlackChannel, TeamsChannel *string
}

// Person is the managed user a chat ID names.
type Person struct {
	Member kernel.MemberID
	Login  string
	Groups []string
}

// Store keeps the grants. A grant of another account is port.ErrNotFound. A
// method given an expect changes nothing and answers kernel.ErrStale when
// expect does not accept the grant's version.
type Store interface {
	// ChatGrants are up to limit of acct's grants in ID order from the first
	// after after, of one system unless it is empty.
	ChatGrants(ctx context.Context, acct kernel.AccountID, system accessapi.ChatSystem, after kernel.ULID, limit int) ([]Grant, error)
	ChatGrant(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (Grant, error)
	// CreateChatGrant and UpdateChatGrant answer a *Taken for a channel that
	// has a grant.
	CreateChatGrant(ctx context.Context, g Grant, e kernel.AuditEntry) error
	UpdateChatGrant(ctx context.Context, g Grant, expect kernel.Expect, e kernel.AuditEntry) error
	// DeleteChatGrant deletes the grant and its bindings.
	DeleteChatGrant(ctx context.Context, acct kernel.AccountID, id kernel.ULID, expect kernel.Expect, e kernel.AuditEntry) error
	// ChannelGrant is the ID of the channel's grant, zero without one.
	ChannelGrant(ctx context.Context, acct kernel.AccountID, system accessapi.ChatSystem, channel string) (kernel.ULID, error)
	// ChatPerson is the active managed user holding the chat ID, and false
	// when none does or when several do.
	ChatPerson(ctx context.Context, acct kernel.AccountID, system accessapi.ChatSystem, id string) (Person, bool, error)
	// ChatLogin is what the account's login policies grant r, nothing when
	// they refuse it, when it has none or when it is not under them.
	ChatLogin(ctx context.Context, r accessapi.ChatRequest) ([]binding.Binding, error)
}

// Snapshots answers an account's authorization as it is now, compared with
// the store at each call.
type Snapshots interface {
	Current(ctx context.Context, acct kernel.AccountID) (*authz.Snapshot, error)
}

// Deps are what the service needs.
type Deps struct {
	Store     Store
	Snapshots Snapshots
	Now       func() time.Time
}

// Service manages the grants and decides requests.
type Service struct{ d Deps }

// NewService returns the service on d.
func NewService(d Deps) *Service { return &Service{d: d} }

var _ accessapi.ChatAuthorizer = (*Service)(nil)

// AuthorizeChat decides r.
func (s *Service) AuthorizeChat(ctx context.Context, r accessapi.ChatRequest) (accessapi.ChatAccess, error) {
	if r.Account.IsZero() || words[r.System] == "" || r.Channel.ID == "" || r.User.ID == "" {
		return accessapi.ChatAccess{}, nil
	}
	snap, err := s.d.Snapshots.Current(ctx, r.Account)
	if err != nil {
		return accessapi.ChatAccess{}, err //nolint:wrapcheck // the snapshots name the read
	}
	person, known, err := s.d.Store.ChatPerson(ctx, r.Account, r.System, r.User.ID)
	if err != nil {
		return accessapi.ChatAccess{}, err //nolint:wrapcheck // the store names the read
	}
	if snap.Scheme() == accessapi.LoginPolicies {
		granted, err := s.d.Store.ChatLogin(ctx, r)
		if err != nil {
			return accessapi.ChatAccess{}, err //nolint:wrapcheck // as above
		}
		return accessapi.NewChatAccess(person.Member, person.Login, func(action accessapi.Action, space kernel.ULID) bool {
			return snap.Covers(granted, action, space)
		}), nil
	}
	// A channel can be shared with another company, whose people the account's
	// admin gives access one by one.
	var granted []binding.Binding
	if r.User.InTeam {
		grant, err := s.d.Store.ChannelGrant(ctx, r.Account, r.System, r.Channel.ID)
		if err != nil {
			return accessapi.ChatAccess{}, err //nolint:wrapcheck // as above
		}
		granted = snap.ChannelBindings(grant)
	}
	who := authz.Who{Account: r.Account, Kind: kernel.PrincipalUser, Actor: person.Member.ULID, Member: person.Member, Teams: person.Groups}
	return accessapi.NewChatAccess(person.Member, person.Login, func(action accessapi.Action, space kernel.ULID) bool {
		return snap.Covers(granted, action, space) || known && snap.Authorize(who, action, space)
	}), nil
}

// Grants are up to limit of p's account's grants of system, of every system
// when it is empty, from the first after after.
func (s *Service) Grants(ctx context.Context, p kernel.Principal, system accessapi.ChatSystem, after kernel.ULID, limit int) ([]Grant, error) {
	return s.d.Store.ChatGrants(ctx, p.AccountID, system, after, limit) //nolint:wrapcheck // the store names the read
}

// Grant reads the grant id names in p's account.
func (s *Service) Grant(ctx context.Context, p kernel.Principal, id string) (Grant, error) {
	parsed, err := kernel.ParseULID(id)
	if err != nil {
		return Grant{}, fmt.Errorf("%w: managed user group integration %q", port.ErrNotFound, id)
	}
	return s.d.Store.ChatGrant(ctx, p.AccountID, parsed) //nolint:wrapcheck // as above
}

// Create creates a grant for a channel of system. What it allows is bound to
// it in the caller's transaction.
func (s *Service) Create(ctx context.Context, p kernel.Principal, remoteIP string, system accessapi.ChatSystem, in Input) (Grant, error) {
	channel, err := in.channel(system)
	if err != nil {
		return Grant{}, err
	}
	g := Grant{Account: p.AccountID, ID: kernel.NewULID(), Name: in.Name, System: system, Channel: channel, CreatedAt: s.d.Now(), Version: 1}
	return g, s.d.Store.CreateChatGrant(ctx, g, s.entry(p, remoteIP, ActionCreate, "CREATE", g)) //nolint:wrapcheck // the store names the write
}

// Update renames the grant id names or moves it to another channel of its
// system, which never changes.
func (s *Service) Update(ctx context.Context, p kernel.Principal, remoteIP, id string, expect kernel.Expect, in Input) (Grant, error) {
	g, err := s.Grant(ctx, p, id)
	if err != nil {
		return Grant{}, err
	}
	if g.Channel, err = in.channel(g.System); err != nil {
		return Grant{}, err
	}
	g.Name = in.Name
	if err := s.d.Store.UpdateChatGrant(ctx, g, expect, s.entry(p, remoteIP, ActionUpdate, "UPDATE", g)); err != nil {
		return Grant{}, err //nolint:wrapcheck // as above
	}
	return s.d.Store.ChatGrant(ctx, p.AccountID, g.ID) //nolint:wrapcheck // as above
}

// Delete deletes the grant id names with what it allows, and answers it as it
// was.
func (s *Service) Delete(ctx context.Context, p kernel.Principal, remoteIP, id string, expect kernel.Expect) (Grant, error) {
	g, err := s.Grant(ctx, p, id)
	if err != nil {
		return Grant{}, err
	}
	return g, s.d.Store.DeleteChatGrant(ctx, p.AccountID, g.ID, expect, s.entry(p, remoteIP, ActionDelete, "DELETE", g)) //nolint:wrapcheck // as above
}

// channel is the one channel a grant of system names, refusing a name, a
// missing channel and one of the other system where the input holds them.
func (in Input) channel(system accessapi.ChatSystem) (string, error) {
	var refused []kernel.FieldError
	refuse := func(pointer, message string) {
		refused = append(refused, kernel.FieldError{Pointer: pointer, Reason: kernel.ReasonRule, Message: message})
	}
	if in.Name == "" {
		refuse("/integrationName", "The integration needs a name.")
	}
	own, other, field, wrong := in.SlackChannel, in.TeamsChannel, "slackChannelID", "teamsChannelID"
	switch system {
	case accessapi.Slack:
	case accessapi.MicrosoftTeams:
		own, other, field, wrong = other, own, wrong, field
	default:
		refuse("/integrationType", "The integration is of type SLACK or MICROSOFT_TEAMS.")
	}
	if own == nil || *own == "" {
		refuse("/"+field, fmt.Sprintf("An integration of type %s needs %s.", system, field))
	}
	if other != nil {
		refuse("/"+wrong, fmt.Sprintf("An integration of type %s has no %s.", system, wrong))
	}
	if refused != nil {
		return "", &kernel.Invalid{Detail: "The integration is refused.", Errors: refused}
	}
	return *own, nil
}

func (s *Service) entry(p kernel.Principal, remoteIP, action, eventType string, g Grant) kernel.AuditEntry {
	// A map of strings always marshals.
	body, _ := json.Marshal(map[string]string{
		"integrationName": g.Name, "integrationType": string(g.System), words[g.System] + "ChannelID": g.Channel,
	})
	return kernel.AuditEntry{
		AccountID: p.AccountID.ULID, Actor: audit.ActorOf(p), Action: action, EventType: eventType,
		AffectedResource: kernel.AuditResource{Type: ResourceGrant, ID: g.ID.String()}, Body: body, RemoteIP: remoteIP, CreatedAt: s.d.Now(),
	}
}
