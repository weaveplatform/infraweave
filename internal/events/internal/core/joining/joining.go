package joining

import (
	"cmp"
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
)

// Cloud is which of Microsoft's clouds a tenant is in.
type Cloud string

// The clouds whose tenants let a customer upload an app. Both have the same
// login and signing keys, and Teams names the address of its bot API itself in
// what it sends.
//
// ref: decision 0015 § "Slack, Teams and pull requests"
const (
	Commercial Cloud = "COMMERCIAL"
	GCC        Cloud = "GCC"
)

// Credentials are a bot's: the tenant it is registered in, the ID and secret of
// its app there, and the tenant's cloud.
type Credentials struct {
	Tenant, AppID string
	Secret        crypt.Value
	Cloud         Cloud
}

// App is a bot. ID names it in its inbound address, and Account is the one whose
// own it is, zero for the installation's.
type App struct {
	ID      string
	Account kernel.AccountID
	Credentials
}

// Names implements connecting.Known.
func (a App) Names() (address, client string) { return a.ID, a.AppID }

// Own reports whether an account entered the bot.
func (a App) Own() bool { return !a.Account.IsZero() }

// Channel is a channel of a team.
type Channel struct{ ID, Name string }

// Team is a team an account is connected to, with the bot that is in it. Address
// is the bot API's that Microsoft vouched for.
type Team struct {
	Account       kernel.AccountID
	App, ID, Name string
	Address       string
	ConnectedAt   time.Time
	Channels      []Channel
}

// Key names a team of an account, whose channels Refresh reads.
type Key struct {
	Account kernel.AccountID `json:"account"`
	Team    string           `json:"team"`
}

// Store keeps bots, codes, and connected teams with their channels. Its writes
// join the caller's transaction.
type Store interface {
	connecting.OwnStore[App, Credentials]

	// SaveCode keeps the hash of a code that connects a team to account.
	SaveCode(ctx context.Context, hash []byte, account kernel.AccountID, expires time.Time) error
	// TakeCode answers the account of a code once, and false for one that was
	// used, has expired by now or never was.
	TakeCode(ctx context.Context, hash []byte, now time.Time) (kernel.AccountID, bool, error)
	// PruneCodes deletes the codes that expired before now.
	PruneCodes(ctx context.Context, now time.Time) error
	// ConnectTeam connects t, or changes what is known of it. ErrTaken when
	// another account holds the team with the same bot.
	ConnectTeam(ctx context.Context, t Team) error
	// TeamOf is the team id that the bot app connects, without its channels,
	// and false when it connects none.
	TeamOf(ctx context.Context, app, id string) (Team, bool, error)
	// TeamWith is a team of account's that has channel, false for none.
	TeamWith(ctx context.Context, account kernel.AccountID, channel string) (Team, bool, error)
	// HoldTeam reads a team for the caller's transaction, until whose end
	// nothing else changes its channels.
	HoldTeam(ctx context.Context, key Key) (Team, bool, error)
	// Teams are account's, with their channels, each by name.
	Teams(ctx context.Context, account kernel.AccountID) ([]Team, error)
	// MoveTeam sets the address of a team's bot API.
	MoveTeam(ctx context.Context, t Team) error
	// RenameTeam names a team, unless its name changed after at.
	RenameTeam(ctx context.Context, t Team, at time.Time) error
	// DescribeTeam names a held team and makes channels all it has.
	DescribeTeam(ctx context.Context, t Team, channels []Channel) error
	// SetChannel adds or renames a channel, unless it changed after at.
	SetChannel(ctx context.Context, t Team, c Channel, at time.Time) error
	DeleteChannel(ctx context.Context, t Team, channel string) error
	// DisconnectTeam forgets a team connected with app before at.
	DisconnectTeam(ctx context.Context, app, id string, at time.Time) error
}

// Microsoft is the part of the bot API that describes a team.
type Microsoft interface {
	TeamName(ctx context.Context, app App, address, team string) (string, error)
	Channels(ctx context.Context, app App, address, team string) ([]Channel, error)
}

// The refusals.
var (
	// ErrNoApp reports that neither the account nor the installation has a bot.
	ErrNoApp = errors.New("no Teams bot is configured")
	// ErrOwnApp reports a code for a bot that needs none.
	ErrOwnApp = errors.New("the account's own bot connects a team when it is added to it")
	// ErrTaken reports a team another account holds with the same bot.
	ErrTaken = errors.New("the team is connected to another account with the same bot")
)

// Deps are the service's. Installation is the bot of the installation's
// settings, nil without one. Public is the address Microsoft reaches this server
// at, and Enqueue has Refresh read a team's channels once the caller's
// transaction commits. Version is the server's, which the app package carries.
type Deps struct {
	Store        Store
	Microsoft    Microsoft
	Installation *Credentials
	Public       string
	Version      string
	Atomic       func(context.Context, func(context.Context) error) error
	Enqueue      func(context.Context, Key) error
	Now          func() time.Time
}

// Service connects accounts to teams.
type Service struct {
	d   Deps
	own connecting.Own[App, Credentials]
}

// New constructs the service on d. Its clock defaults to the process clock.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	d.Public = strings.TrimSuffix(d.Public, "/")
	return &Service{d: d, own: connecting.Own[App, Credentials]{
		Store: d.Store, Atomic: d.Atomic, SetAction: audit.TeamsAppConfigSet, DeleteAction: audit.TeamsAppConfigDelete, Missing: ErrNoApp,
	}}
}

// DefaultApp names the installation's bot in its inbound address. It is no
// ULID, so no account's bot can have it.
//
// ref: decision 0015 § "Slack, Teams and pull requests"
const DefaultApp = "default"

// InboundPattern is the route Teams sends a bot's requests to, beside the API.
// Its parameter names the bot, so that the audience of the request's token is
// known before the request is read.
const InboundPattern = "/webhooks/teams/{appConfigId}"

// Config is the bot an account uses, with an empty AppID without one. Endpoint
// is the address of the account's own bot, whether or not it has entered one: it
// is registered with Microsoft before its credentials exist.
type Config struct {
	Tenant, AppID, Endpoint string
	Cloud                   Cloud
	CanUpdate, CanDelete    bool
}

// Config is the bot of account: its own, or else the installation's, which the
// account can't change.
func (s *Service) Config(ctx context.Context, account kernel.AccountID) (Config, error) {
	id, err := s.own.ID(ctx, account)
	if err != nil {
		return Config{}, err //nolint:wrapcheck // the store names the write
	}
	app, err := s.app(ctx, account)
	if err != nil && !errors.Is(err, ErrNoApp) {
		return Config{}, err
	}
	return Config{
		Tenant: app.Tenant, AppID: app.AppID, Cloud: app.Cloud, CanUpdate: app.Own() || s.d.Installation == nil, CanDelete: app.Own(),
		Endpoint: s.d.Public + strings.Replace(InboundPattern, "{appConfigId}", id.String(), 1),
	}, nil
}

// app is the bot account uses.
func (s *Service) app(ctx context.Context, account kernel.AccountID) (App, error) {
	own, ok, err := s.d.Store.OwnApp(ctx, account)
	if err != nil {
		return App{}, err //nolint:wrapcheck // the store names the read
	}
	if ok {
		return own, nil
	}
	if s.d.Installation == nil {
		return App{}, ErrNoApp
	}
	return App{ID: DefaultApp, Credentials: *s.d.Installation}, nil
}

// Inbound is the bot that the address of a request names, false for one that no
// request can come to.
func (s *Service) Inbound(ctx context.Context, id string) (App, bool, error) {
	if id == DefaultApp {
		if s.d.Installation == nil {
			return App{}, false, nil
		}
		return App{ID: DefaultApp, Credentials: *s.d.Installation}, true, nil
	}
	return s.own.Inbound(ctx, id) //nolint:wrapcheck // the store names the read
}

// Reach is the team of account's that has channel and the bot that is in it,
// false for a channel no bot of the account's reaches.
func (s *Service) Reach(ctx context.Context, account kernel.AccountID, channel string) (App, Team, bool, error) {
	t, ok, err := s.d.Store.TeamWith(ctx, account, channel)
	if err != nil || !ok {
		return App{}, Team{}, false, err //nolint:wrapcheck // the store names the read
	}
	app, ok, err := s.Inbound(ctx, t.App)
	return app, t, ok, err
}

// Input is a bot's credentials as an admin enters them.
type Input struct{ Tenant, AppID, Secret, Cloud string }

var guid = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// IsID reports whether id is one that Entra gives a tenant or an app.
func IsID(id string) bool { return guid.MatchString(strings.ToLower(id)) }

func (in Input) credentials() (Credentials, error) {
	c := Credentials{
		Tenant: strings.ToLower(strings.TrimSpace(in.Tenant)), AppID: strings.ToLower(strings.TrimSpace(in.AppID)),
		Secret: crypt.NewValue([]byte(strings.TrimSpace(in.Secret))), Cloud: cmp.Or(Cloud(in.Cloud), Commercial),
	}
	var refused []kernel.FieldError
	refuse := func(pointer, message string) {
		refused = append(refused, kernel.FieldError{Pointer: pointer, Reason: kernel.ReasonFormat, Message: message})
	}
	if !IsID(c.Tenant) {
		refuse("/tenantID", "tenantID must be the ID of the bot's Entra tenant, such as 11111111-1111-4111-8111-111111111111")
	}
	if !IsID(c.AppID) {
		refuse("/appID", "appID must be the ID of the bot's Entra app, such as 11111111-1111-4111-8111-111111111111")
	}
	if len(c.Secret.Reveal()) == 0 {
		refused = append(refused, kernel.FieldError{Pointer: "/clientSecret", Reason: kernel.ReasonRequired, Message: "clientSecret must not be empty"})
	}
	if c.Cloud != Commercial && c.Cloud != GCC {
		refuse("/cloud", "cloud must be COMMERCIAL or GCC")
	}
	if refused != nil {
		return Credentials{}, &kernel.Invalid{Detail: "The Teams bot is refused.", Errors: refused}
	}
	return c, nil
}

// SetApp enters the account's own bot, which replaces the installation's for it.
func (s *Service) SetApp(ctx context.Context, p kernel.Principal, in Input) (Config, error) {
	c, err := in.credentials()
	if err != nil {
		return Config{}, err
	}
	if err := s.own.Set(ctx, p, c.AppID, c); err != nil {
		return Config{}, err //nolint:wrapcheck // the store names the write
	}
	return s.Config(ctx, p.AccountID)
}

// DeleteApp forgets the account's own bot and the teams connected with it, and
// answers the bot the account uses from now on.
func (s *Service) DeleteApp(ctx context.Context, p kernel.Principal) (Config, error) {
	if err := s.own.Delete(ctx, p); err != nil {
		return Config{}, err //nolint:wrapcheck // the store names the write, or ErrNoApp
	}
	return s.Config(ctx, p.AccountID)
}

// Teams are those account is connected to.
func (s *Service) Teams(ctx context.Context, account kernel.AccountID) ([]Team, error) {
	return s.d.Store.Teams(ctx, account) //nolint:wrapcheck // the store names the read
}
