package connecting

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
)

// Environment is which Slack a workspace is in.
type Environment string

// The Slack environments. GovSlack has hosts and apps of its own.
const (
	Commercial Environment = "COMMERCIAL"
	GovSlack   Environment = "GOVSLACK"
)

// The IDs that name the installation's apps in their inbound addresses.
// Neither is a ULID, so no account's app can have one of them.
//
// ref: decision 0015 § "Slack, Teams and pull requests"
const (
	DefaultApp    = "default"
	DefaultGovApp = "default-gov"
)

// Credentials are what Slack gives the owner of an app.
type Credentials struct {
	ClientID      string
	ClientSecret  crypt.Value
	SigningSecret crypt.Value
}

// App is a Slack app. Account is the one whose own app it is, zero for the
// installation's.
type App struct {
	ID      string
	Account kernel.AccountID
	Credentials
}

// Own reports whether an account entered the app.
func (a App) Own() bool { return !a.Account.IsZero() }

// Installation holds the apps the installation's settings name, nil for one
// they don't.
type Installation struct{ Commercial, Gov *Credentials }

func (i Installation) app(id string) (App, bool) {
	credentials := i.Commercial
	if id == DefaultGovApp {
		credentials = i.Gov
	}
	if credentials == nil || id != DefaultApp && id != DefaultGovApp {
		return App{}, false
	}
	return App{ID: id, Credentials: *credentials}, true
}

// Workspace is the Slack workspace an account is connected to, and the app
// it was connected with.
type Workspace struct {
	Account     kernel.AccountID
	App         string
	Environment Environment
	TeamID      string
	TeamName    string
	ConnectedAt time.Time
}

// Connected is a workspace with the token its messages are sent with.
type Connected struct {
	Workspace
	Token crypt.Value
}

// State is one attempt to connect a workspace, which only the caller that
// started it can finish, once and before Expires. Hash is what is stored of
// the value Slack sends back.
type State struct {
	Hash        []byte
	Account     kernel.AccountID
	Actor       kernel.ULID
	App         string
	Environment Environment
	Expires     time.Time
}

// Installed is what Slack answers when a workspace's admin has accepted the
// app. TeamID is empty for an installation to a whole organization.
type Installed struct {
	TeamID, TeamName string
	Token            crypt.Value
}

// Store keeps apps, attempts to connect and connected workspaces. Its writes
// join the caller's transaction.
type Store interface {
	// AppID is the ID of account's own app, which it keeps from then on. It
	// is fresh for an account that had none.
	AppID(ctx context.Context, account kernel.AccountID, fresh kernel.ULID) (kernel.ULID, error)
	// OwnApp is account's own app, false when it has entered none.
	OwnApp(ctx context.Context, account kernel.AccountID) (App, bool, error)
	// AppByID is the app an inbound address names, false when it has no
	// credentials.
	AppByID(ctx context.Context, id kernel.ULID) (App, bool, error)
	// SetApp sets the credentials of the app AppID answered.
	SetApp(ctx context.Context, account kernel.AccountID, c Credentials) error
	// ClearApp forgets the credentials and keeps the ID.
	ClearApp(ctx context.Context, account kernel.AccountID) error
	SaveState(ctx context.Context, s State) error
	// TakeState answers the attempt hash names once, and false for one that
	// was finished, has expired by now or is not actor's in account.
	TakeState(ctx context.Context, hash []byte, account kernel.AccountID, actor kernel.ULID, now time.Time) (State, bool, error)
	// PruneStates deletes the attempts that expired before now.
	PruneStates(ctx context.Context, now time.Time) error
	// Connect replaces account's workspace. ErrTaken when another account
	// holds the workspace with the same app.
	Connect(ctx context.Context, w Workspace, token crypt.Value) error
	// Connection is account's workspace, ErrNotConnected without one.
	Connection(ctx context.Context, account kernel.AccountID) (Connected, error)
	// Disconnect forgets the workspace connected with app before at.
	Disconnect(ctx context.Context, app, team string, at time.Time) error
	// DisconnectOwn forgets account's workspace when it was connected with
	// app.
	DisconnectOwn(ctx context.Context, account kernel.AccountID, app string) error
	Audit(ctx context.Context, e kernel.AuditEntry) error
}

// Slack is the part of Slack that connects a workspace.
type Slack interface {
	// AuthorizeURL is where an admin of the workspace accepts the app.
	AuthorizeURL(e Environment, client string, scopes []string, redirect, state string) string
	// Exchange turns the code Slack sent back into the app's token.
	Exchange(ctx context.Context, e Environment, c Credentials, code, redirect string) (Installed, error)
}

// The refusals.
var (
	// ErrNoApp reports an environment that neither the account nor the
	// installation has an app for.
	ErrNoApp = errors.New("no Slack app is configured")
	// ErrState reports an attempt to connect that can't be finished.
	ErrState = errors.New("the attempt to connect Slack has expired, was finished already, or was started by someone else")
	// ErrDeclined reports that Slack sent the person back without a code.
	ErrDeclined = errors.New("the app was not accepted in Slack")
	// ErrTaken reports a workspace another account holds with the same app.
	ErrTaken = errors.New("the Slack workspace is connected to another account with the same app")
	// ErrNoTeam reports an installation to an organization, whose token names
	// no workspace.
	ErrNoTeam = errors.New("the app was installed to a Slack organization and not to one workspace")
	// ErrNotConnected reports an account without a workspace.
	ErrNotConnected = errors.New("no Slack workspace is connected")
)

// Deps are the service's. Public is the address Slack reaches this server
// at.
type Deps struct {
	Store        Store
	Slack        Slack
	Installation Installation
	Public       string
	Atomic       func(context.Context, func(context.Context) error) error
	Now          func() time.Time
}

// Service connects accounts to Slack workspaces.
type Service struct{ d Deps }

// New constructs the service on d. Its clock defaults to the process clock.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	d.Public = strings.TrimSuffix(d.Public, "/")
	return &Service{d: d}
}

// Config is the Slack app an account uses. ClientID is empty without one.
type Config struct {
	ClientID             string
	CanUpdate, CanDelete bool
	Gov                  bool
}

// Gov reports whether the installation has an app for GovSlack.
func (s *Service) Gov() bool { return s.d.Installation.Gov != nil }

// Config is the app of account: its own, or else the installation's, which
// the account can't change.
func (s *Service) Config(ctx context.Context, account kernel.AccountID) (Config, error) {
	own, ok, err := s.d.Store.OwnApp(ctx, account)
	switch {
	case err != nil:
		return Config{}, err //nolint:wrapcheck // the store names the read
	case ok:
		return Config{ClientID: own.ClientID, CanUpdate: true, CanDelete: true, Gov: s.Gov()}, nil
	case s.d.Installation.Commercial != nil:
		return Config{ClientID: s.d.Installation.Commercial.ClientID, Gov: s.Gov()}, nil
	}
	return Config{CanUpdate: true, Gov: s.Gov()}, nil
}

// app is the app account connects a workspace of e with.
func (s *Service) app(ctx context.Context, account kernel.AccountID, e Environment) (App, error) {
	own, ok, err := s.d.Store.OwnApp(ctx, account)
	if err != nil || ok {
		return own, err //nolint:wrapcheck // the store names the read
	}
	id := DefaultApp
	if e == GovSlack {
		id = DefaultGovApp
	}
	if app, ok := s.d.Installation.app(id); ok {
		return app, nil
	}
	return App{}, ErrNoApp
}

// Inbound is the app the address of a request from Slack names, false for
// one that no request can come from.
func (s *Service) Inbound(ctx context.Context, id string) (App, bool, error) {
	if app, ok := s.d.Installation.app(id); ok {
		return app, true, nil
	}
	own, err := kernel.ParseULID(id)
	if err != nil {
		return App{}, false, nil //nolint:nilerr // an address nobody was given
	}
	return s.d.Store.AppByID(ctx, own) //nolint:wrapcheck // the store names the read
}

// stateLife is how long an admin may take to accept the app in Slack.
const stateLife = 10 * time.Minute

func digest(state string) []byte {
	sum := sha256.Sum256([]byte(state))
	return sum[:]
}

func (s *Service) redirect() string { return s.d.Public + CallbackPattern }

// Redirect starts an attempt to connect a workspace of e to p's account and
// answers where in Slack p continues.
func (s *Service) Redirect(ctx context.Context, p kernel.Principal, e Environment) (string, error) {
	app, err := s.app(ctx, p.AccountID, e)
	if err != nil {
		return "", err
	}
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // never fails
	value, now := base64.RawURLEncoding.EncodeToString(raw), s.d.Now()
	err = s.d.Atomic(ctx, func(ctx context.Context) error {
		if err := s.d.Store.PruneStates(ctx, now); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		//nolint:wrapcheck // as above
		return s.d.Store.SaveState(ctx, State{
			Hash: digest(value), Account: p.AccountID, Actor: p.ActorID, App: app.ID, Environment: e, Expires: now.Add(stateLife),
		})
	})
	if err != nil {
		return "", err
	}
	return s.d.Slack.AuthorizeURL(e, app.ClientID, Scopes, s.redirect(), value), nil
}

// Callback is what Slack sends p's browser back with.
type Callback struct{ State, Code, Error string }

// Connect finishes the attempt in names and connects p's account to the
// workspace whose admin accepted the app.
func (s *Service) Connect(ctx context.Context, p kernel.Principal, in Callback) (Workspace, error) {
	var state State
	err := s.d.Atomic(ctx, func(ctx context.Context) error {
		var ok bool
		var err error
		state, ok, err = s.d.Store.TakeState(ctx, digest(in.State), p.AccountID, p.ActorID, s.d.Now())
		if err == nil && !ok {
			err = ErrState
		}
		return err //nolint:wrapcheck // the store names the read
	})
	if err != nil {
		return Workspace{}, err
	}
	if in.Code == "" {
		return Workspace{}, fmt.Errorf("%w: Slack answered %q", ErrDeclined, in.Error)
	}
	app, ok, err := s.Inbound(ctx, state.App)
	if err != nil {
		return Workspace{}, err
	}
	if !ok {
		return Workspace{}, ErrNoApp
	}
	got, err := s.d.Slack.Exchange(ctx, state.Environment, app.Credentials, in.Code, s.redirect())
	if err != nil {
		return Workspace{}, err //nolint:wrapcheck // names Slack's refusal
	}
	if got.TeamID == "" {
		return Workspace{}, ErrNoTeam
	}
	w := Workspace{
		Account: p.AccountID, App: app.ID, Environment: state.Environment, TeamID: got.TeamID, TeamName: got.TeamName, ConnectedAt: s.d.Now(),
	}
	return w, s.d.Atomic(ctx, func(ctx context.Context) error {
		if err := s.d.Store.Connect(ctx, w, got.Token); err != nil {
			return err //nolint:wrapcheck // the store names the write, or ErrTaken
		}
		return s.audit(ctx, p, "slack_integration.connect", "CREATE", w.TeamID, w.TeamName)
	})
}

// Workspace is the workspace account is connected to.
func (s *Service) Workspace(ctx context.Context, account kernel.AccountID) (Workspace, error) {
	c, err := s.d.Store.Connection(ctx, account)
	return c.Workspace, err //nolint:wrapcheck // the store names the read
}

// Count is 1 for an account that is connected to a workspace.
func (s *Service) Count(ctx context.Context, account kernel.AccountID) (int32, error) {
	_, err := s.d.Store.Connection(ctx, account)
	if errors.Is(err, ErrNotConnected) {
		return 0, nil
	}
	if err != nil {
		return 0, err //nolint:wrapcheck // as above
	}
	return 1, nil
}

// Removed forgets the workspace team, whose admins removed app from it at.
// Slack repeats what it says when an answer gets lost, so a removal from
// before the workspace was connected again changes nothing.
func (s *Service) Removed(ctx context.Context, app, team string, at time.Time) error {
	return s.d.Atomic(ctx, func(ctx context.Context) error {
		return s.d.Store.Disconnect(ctx, app, team, at) //nolint:wrapcheck // the store names the write
	})
}
