package teams

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/azcore"
	"github.com/Azure/azure-sdk-for-go/sdk/azcore/policy"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedchatservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/test/lab/chatlive"
	"github.com/weaveplatform/infraweave/test/lab/chatlive/msgraph"
)

// The variables the run reads, and the settings of the hosted-chat-services
// environment that set them in CI.
const (
	envTenant      = "LAB_TEAMS_TENANT_ID"
	envApp         = "LAB_TEAMS_APP_ID"
	envSecret      = "LAB_TEAMS_CLIENT_SECRET" //nolint:gosec // a variable's name
	envCatalog     = "LAB_TEAMS_CATALOG_APP_ID"
	envTeam        = "LAB_TEAMS_TEAM_ID"
	envBot         = "LAB_TEAMS_BOT_RESOURCE_ID"
	settingTenant  = "CHAT_TEAMS_TENANT_ID"
	settingApp     = "CHAT_TEAMS_APP_ID"
	settingSecret  = "CHAT_TEAMS_CLIENT_SECRET" //nolint:gosec // as above
	settingCatalog = "CHAT_TEAMS_CATALOG_APP_ID"
	settingTeam    = "CHAT_TEAMS_TEAM_ID"
	settingBot     = "CHAT_TEAMS_BOT_RESOURCE_ID"
)

// Service is Microsoft Teams.
type Service struct {
	// Login, Graph and Azure are where Microsoft is; empty is its own
	// addresses. Only a test sets them, to a fake.
	Login, Graph, Azure string
	// Address leads a public address to origin on loopback, where nothing
	// listens yet, and answers it and what ends it. directory is empty and
	// private to the run. nil is a quick tunnel, which runs on Linux alone.
	Address func(ctx context.Context, directory, origin string) (public string, end func(context.Context) error, err error)
}

var _ hostedchatservices.Service = Service{}

// Spec is what Teams is to the platform.
func (Service) Spec() hostedchatservices.Spec {
	return hostedchatservices.Spec{Name: "teams", Prerequisites: []hostedchatservices.Prerequisite{
		{Env: envTenant, Setting: settingTenant},
		{Env: envApp, Setting: settingApp},
		{Env: envSecret, Setting: settingSecret},
		{Env: envCatalog, Setting: settingCatalog},
		{Env: envTeam, Setting: settingTeam},
		{Env: envBot, Setting: settingBot},
	}, Leaves: "channels"}
}

// quick is a quick tunnel that has been proven to lead here.
func quick(ctx context.Context, directory, origin string) (string, func(context.Context) error, error) {
	public, end, err := tunnel.Quick{}.Open(ctx, directory, origin)
	if err != nil {
		return "", nil, err //nolint:wrapcheck // names the tunnel
	}
	if err := (tunnel.Reach{}).Prove(ctx, public, strings.TrimPrefix(origin, "http://")); err != nil {
		return "", nil, errors.Join(err, end(context.WithoutCancel(ctx)))
	}
	return public, end, nil
}

// run is Microsoft as the run's app reaches it.
type run struct {
	h      hostedchatservices.Host
	login  *login
	graph  *msgraph.Client
	bot    bot
	leadTo func(ctx context.Context, directory, origin string) (string, func(context.Context) error, error)
}

func or(value, usual string) string {
	if value == "" {
		return usual
	}
	return value
}

func (s Service) run(h hostedchatservices.Host) (run, error) {
	get := func(name string) string { return strings.TrimSpace(h.Getenv(name)) }
	l := &login{
		origin: or(s.Login, "https://login.microsoftonline.com"), tenant: get(envTenant), app: get(envApp), secret: get(envSecret), h: h,
		tokens: map[string]azcore.AccessToken{},
	}
	graph, err := msgraph.New(l, or(s.Graph, msgraph.Origin), get(envTeam), get(envCatalog))
	if err != nil {
		return run{}, err //nolint:wrapcheck // names Microsoft Graph
	}
	leadTo := s.Address
	if leadTo == nil {
		leadTo = quick
	}
	return run{h: h, login: l, graph: graph, bot: bot{origin: or(s.Azure, "https://management.azure.com"), id: get(envBot), login: l}, leadTo: leadTo}, nil
}

func wrong(setting string, err error) error {
	return fmt.Errorf("%w: the %s environment's %s: %w", hostedchatservices.ErrPrerequisite, hostedchatservices.Environment, setting, err)
}

// botID is the form of a bot's resource ID, which becomes a path of Azure's.
var botID = regexp.MustCompile(`(?i)^/subscriptions/[0-9a-f-]{36}/resourceGroups/[\w.()-]+/providers/Microsoft\.BotService/botServices/[\w-]+$`)

var errBotID = errors.New("it is not the resource ID of an Azure bot")

// Check signs in, asks for a licence, and then for the team and the bot. The
// licence goes first: without one the team cannot be reached, which is no
// mistake of a setting.
func (s Service) Check(ctx context.Context, h hostedchatservices.Host) (hostedchatservices.Target, error) {
	var none hostedchatservices.Target
	r, err := s.run(h)
	if err != nil {
		return none, err
	}
	if _, err := r.login.GetToken(ctx, policy.TokenRequestOptions{Scopes: []string{forGraph}}); err != nil {
		return none, wrong(signIn(err), err)
	}
	why, err := r.graph.Unlicensed(ctx)
	if err != nil {
		return none, wrong(settingApp, err)
	}
	if why != "" {
		return none, fmt.Errorf("%w: %s", hostedchatservices.ErrSkipped, why)
	}
	if _, err := r.graph.Installed(ctx); err != nil {
		return none, wrong(settingTeam, err)
	}
	if !botID.MatchString(r.bot.id) {
		return none, wrong(settingBot, errBotID)
	}
	_, properties, err := r.bot.properties(ctx)
	if err != nil {
		return none, wrong(settingBot, err)
	}
	if app, _ := properties["msaAppId"].(string); !strings.EqualFold(app, r.login.app) {
		return none, wrong(settingBot, fmt.Errorf("%w: the bot belongs to another app than %s", ErrMicrosoft, settingApp))
	}
	// Admit keeps the settings themselves out of what the run publishes.
	return hostedchatservices.Target{Identifiers: []evidence.Identifier{{Key: "Teams team", Value: strings.TrimSpace(h.Getenv(envTeam))}}}, nil
}

// signIn is the setting that a refused sign-in is about.
//
// ref: https://learn.microsoft.com/en-us/entra/identity-platform/reference-error-codes
func signIn(err error) string {
	r, ok := errors.AsType[*refusal](err)
	switch {
	case ok && r.code == "unauthorized_client":
		return settingApp
	case ok && r.code == "invalid_request":
		return settingTenant
	}
	return settingSecret
}

const (
	// pause is between two attempts, and attempts bounds them: a permission
	// takes effect seconds after the app is added, and the app can be removed
	// seconds after that.
	pause    = 5 * time.Second
	attempts = 24
)

// again repeats do while Graph refuses it as it does what has not settled.
func (r run) again(ctx context.Context, do func() error) error {
	for attempt := 1; ; attempt++ {
		err := do()
		if attempt == attempts || !unsettled(err) {
			return err
		}
		if waited := r.h.Wait(ctx, pause); waited != nil {
			return errors.Join(err, waited)
		}
	}
}

func (r run) install(ctx context.Context) error {
	err := r.again(ctx, func() error {
		// An attempt that Graph refused can have added the app all the same.
		if in, err := r.graph.Installed(ctx); in || err != nil {
			return err //nolint:wrapcheck // names Microsoft Graph
		}
		return r.graph.Install(ctx) //nolint:wrapcheck // as above
	})
	return errors.Join(err, r.shown(ctx, err, true))
}

func (r run) uninstall(ctx context.Context) error {
	err := r.again(ctx, func() error { return r.graph.Uninstall(ctx) }) //nolint:wrapcheck // as above
	return errors.Join(err, r.shown(ctx, err, false))
}

// shown waits, unless the change failed, until Graph lists the app in the team
// or no longer does. The next change goes by that list, and does nothing when
// it is behind.
func (r run) shown(ctx context.Context, failed error, want bool) error {
	if failed != nil {
		return nil
	}
	for range attempts {
		in, err := r.graph.Installed(ctx)
		if err == nil && in == want {
			return nil
		}
		if err != nil && !unsettled(err) {
			return err //nolint:wrapcheck // names Microsoft Graph
		}
		if err := r.h.Wait(ctx, pause); err != nil {
			return err //nolint:wrapcheck // the platform's own
		}
	}
	return fmt.Errorf("%w does not list the app in the team as it was changed: want it there %t", ErrMicrosoft, want)
}

// unsettled is whether Graph can refuse with err what it will do in a moment.
func unsettled(err error) bool {
	return msgraph.Refused(
		err,
		http.StatusForbidden, http.StatusNotFound, http.StatusConflict,
		http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout,
	)
}

// ours starts the name of every channel a run makes, by which a later run
// finds the ones that were left.
const ours = "infraweave run "

// Clean deletes the channels runs left, which takes the app being in the team,
// then removes the app and clears the bot's address, each whether or not the
// one before failed.
func (s Service) Clean(ctx context.Context, h hostedchatservices.Host) (int, error) {
	r, err := s.run(h)
	if err != nil {
		return 0, err
	}
	n, left := r.deleteChannels(ctx)
	return n, errors.Join(left, r.uninstall(ctx), r.bot.lead(ctx, ""))
}

func (r run) deleteChannels(ctx context.Context) (int, error) {
	if err := r.install(ctx); err != nil {
		return 0, wrong(settingCatalog, err)
	}
	var all []msgraph.Channel
	if err := r.again(ctx, func() (err error) {
		all, err = r.graph.Channels(ctx)
		return err //nolint:wrapcheck // names Microsoft Graph
	}); err != nil {
		return 0, err
	}
	n := 0
	var errs []error
	for _, c := range all {
		r.h.Identifier(c.ID, "channel")
		if !strings.HasPrefix(c.Name, ours) {
			continue
		}
		if err := r.drop(ctx, c.ID); err != nil {
			errs = append(errs, err)
			continue
		}
		n++
	}
	return n, errors.Join(errs...)
}

func (r run) drop(ctx context.Context, id string) error {
	tried := false
	return r.again(ctx, func() error {
		err := r.graph.DeleteChannel(ctx, id)
		if tried && msgraph.Refused(err, http.StatusNotFound) {
			return nil
		}
		tried = true
		return err //nolint:wrapcheck // as above
	})
}

const (
	// patience is how long an event may take, and settled how many have to
	// arrive one after the other: while a new address takes effect, some
	// events still go to the old one.
	patience = 20 * time.Second
	settled  = 3
	// opening bounds how long a new address may take.
	opening = 10 * time.Minute
)

// Open leads the bot to this machine and makes the run's channel.
func (s Service) Open(ctx context.Context, h hostedchatservices.Host, _ hostedchatservices.Target) (hostedchatservices.Session, error) {
	var none hostedchatservices.Session
	r, err := s.run(h)
	if err != nil {
		return none, err
	}
	dir := filepath.Join(h.Directory, "tunnel")
	if err := os.Mkdir(dir, 0o700); err != nil {
		return none, fmt.Errorf("the tunnel's directory: %w", err)
	}
	address, err := free(ctx)
	if err != nil {
		return none, err
	}
	public, end, err := r.leadTo(ctx, dir, "http://"+address)
	if err != nil {
		return none, fmt.Errorf("the public address: %w", err)
	}
	e, err := enter(ctx, address)
	if err != nil {
		return none, errors.Join(err, end(context.WithoutCancel(ctx)))
	}
	closing := func(ctx context.Context) error { return errors.Join(e.server.Close(), end(ctx)) }
	channel, err := r.ready(ctx, e, public)
	if err != nil {
		return none, errors.Join(err, closing(context.WithoutCancel(ctx)))
	}
	return hostedchatservices.Session{Relay: r.relay(e, channel), Channel: channel, Close: closing}, nil
}

func (r run) ready(ctx context.Context, e *entrance, public string) (string, error) {
	if err := r.bot.lead(ctx, public+messaging); err != nil {
		return "", wrong(settingBot, err)
	}
	if err := r.settle(ctx, e); err != nil {
		return "", err
	}
	c, err := r.create(ctx, "messages")
	return c.ID, err
}

// free is an address of this machine's that nothing listens on.
func free(ctx context.Context) (string, error) {
	l, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("the tunnel's entrance: %w", err)
	}
	return l.Addr().String(), l.Close() //nolint:wrapcheck // a listener just opened
}

// settle adds and removes the app until Microsoft's events arrive, and leaves
// it in the team.
func (r run) settle(ctx context.Context, e *entrance) error {
	begun := r.h.Now()
	for arrived, in := 0, false; arrived < settled || !in; in = !in {
		change := r.install
		if in {
			change = r.uninstall
		}
		before := e.count()
		if err := change(ctx); err != nil {
			return err
		}
		heard, err := r.hears(ctx, e, before)
		if err != nil {
			return err
		}
		if arrived++; !heard {
			arrived = 0
		}
		if took := r.h.Now().Sub(begun); arrived == 0 && took > opening {
			return fmt.Errorf("%w sent no event to the bot's new address within %s", ErrMicrosoft, opening)
		}
	}
	return nil
}

func (r run) hears(ctx context.Context, e *entrance, before int) (bool, error) {
	for waited := time.Duration(0); waited < patience; waited += time.Second {
		if e.count() > before {
			return true, nil
		}
		if err := r.h.Wait(ctx, time.Second); err != nil {
			return false, err //nolint:wrapcheck // the platform's own
		}
	}
	return e.count() > before, nil
}

// create makes a channel that a later run knows as one of a run's.
func (r run) create(ctx context.Context, name string) (chatlive.Channel, error) {
	c := chatlive.Channel{Name: called(name, r.h.Now())}
	err := r.again(ctx, func() (err error) {
		c.ID, err = r.graph.CreateChannel(ctx, c.Name)
		return err //nolint:wrapcheck // names Microsoft Graph
	})
	r.h.Identifier(c.ID, "channel")
	return c, err
}

// called is name as a run's channel has it. The time keeps it apart from a
// deleted channel's, whose name Teams holds on to.
func called(name string, now time.Time) string {
	return ours + now.UTC().Format("0102 150405.000") + " " + name
}
