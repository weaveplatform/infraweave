package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"reflect"
	"strings"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	accessassembly "github.com/weaveplatform/infraweave/internal/access/assembly"
	cloudassembly "github.com/weaveplatform/infraweave/internal/cloud/assembly"
	eventsassembly "github.com/weaveplatform/infraweave/internal/events/assembly"
	featuresassembly "github.com/weaveplatform/infraweave/internal/features/assembly"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/crypt/kek"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/middleware"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/middleware/idempotency"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/middleware/ratelimit"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/serve"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/observe"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql"
	registryassembly "github.com/weaveplatform/infraweave/internal/registry/assembly"
	runsassembly "github.com/weaveplatform/infraweave/internal/runs/assembly"
	stateassembly "github.com/weaveplatform/infraweave/internal/state/assembly"
	vcsassembly "github.com/weaveplatform/infraweave/internal/vcs/assembly"
	vendorsassembly "github.com/weaveplatform/infraweave/internal/vendors/assembly"
	workersassembly "github.com/weaveplatform/infraweave/internal/workers/assembly"
)

// Config is every setting, keyed as in the YAML file.
type Config struct {
	Server   Server            `mapstructure:"server"`
	Database sql.Config        `mapstructure:"database"`
	Log      observe.LogConfig `mapstructure:"log"`
	Queue    queue.Config      `mapstructure:"queue"`
	// Telemetry is where the process's metrics go.
	//
	// ref: decision 0017
	Telemetry observe.TelemetryConfig `mapstructure:"telemetry"`
	Events    EventsSettings          `mapstructure:"events"`
	// Audit is how long the audit trail is kept.
	//
	// ref: decision 0015
	Audit   eventsassembly.AuditSettings `mapstructure:"audit"`
	Secrets crypt.Config                 `mapstructure:"secrets"`
	// Expressions are the limits every expression evaluation runs under.
	//
	// ref: decision 0024
	Expressions expr.Config `mapstructure:"expressions"`
	// ObjectStore is the object storage that holds blobs beside
	// PostgreSQL; Load checks its settings, and the process modes require
	// its driver.
	//
	// ref: decision 0005
	ObjectStore objectstore.Config `mapstructure:"objectstore"`
	// Auth is the access domain's: token lifetimes, the issuer and the
	// signing keys.
	//
	// ref: decision 0006
	Auth accessassembly.Settings `mapstructure:"auth"`
	// Features is the features domain's: the features switched off for
	// the whole installation.
	//
	// ref: decision 0021
	Features featuresassembly.Settings `mapstructure:"features"`
	// Vendors is the vendors domain's: the release indexes the version
	// catalogue refreshes from.
	//
	// ref: decision 0011
	Vendors vendorsassembly.Settings `mapstructure:"vendors"`
	// VCS is the vcs domain's: the certificate authorities trusted for a
	// repository's host and provider API locations.
	//
	// ref: decision 0012
	VCS vcsassembly.Settings `mapstructure:"vcs"`
	// Slack is the events domain's: the Slack apps of the installation, which
	// accounts without an app of their own use, and where Slack is.
	//
	// ref: decision 0015
	Slack eventsassembly.SlackSettings `mapstructure:"slack"`
	// Teams is the events domain's: the Teams bot of the installation, which
	// accounts without a bot of their own use, and where Microsoft's login is.
	//
	// ref: decision 0015
	Teams  eventsassembly.TeamsSettings `mapstructure:"teams"`
	Policy PolicySettings               `mapstructure:"policy"`
	// Worker is the workers domain's: the longest a worker's poll is
	// held, and how long a worker goes unseen before it is offline.
	//
	// ref: decision 0008
	Worker workersassembly.Settings `mapstructure:"worker"`
	// Run is the runs domain's: how long a worker goes unseen before its
	// run is lost, and the preparing timeout of a pool that sets none.
	//
	// ref: decision 0008
	Run runsassembly.Settings `mapstructure:"run"`
	// Runs controls repository runtime configuration validation.
	Runs runsassembly.RuntimeSettings `mapstructure:"runs"`
	// Registry is the registry domain's: the largest archive of a module
	// version.
	//
	// ref: decision 0014
	Registry registryassembly.Settings `mapstructure:"registry"`
	// State is the state domain's: the largest state version a write may
	// carry, and how long a version is kept once a newer one replaces it.
	//
	// ref: decision 0010
	State stateassembly.Settings `mapstructure:"state"`
	// Cloud is the cloud domain's: where the server reaches AWS STS to
	// assume AWS integrations' roles, and the operator's Entra application
	// that creates Azure integrations' applications, which needs Microsoft
	// Graph's Application.ReadWrite.OwnedBy application permission.
	//
	// ref: decision 0006 "AWS external ID and session name"
	Cloud cloudassembly.Settings `mapstructure:"cloud"`
}

// Server holds the server settings: the listeners under server.listen,
// server.admin_listen and server.shutdown, the API's rate limits and
// idempotency keys under server.rate_limit and server.idempotency, and
// server.public_url.
//
// ref: decision 0003
type Server struct {
	serve.Config `mapstructure:",squash"`

	// PublicURL is server.public_url: the origin clients reach infraweave
	// at, from which every absolute URL it emits derives, the token issuer
	// among them. The modes that serve the API require it
	// (RequirePublicURL).
	//
	// ref: decision 0020
	PublicURL string `mapstructure:"public_url"`

	// MaxBodyBytes is server.max_body_bytes: the largest request body any
	// API surface reads. A larger one answers 413 payload-too-large before
	// any control or handler buffers it.
	//
	// ref: decision 0003 § "API surfaces"
	MaxBodyBytes int64 `mapstructure:"max_body_bytes"`

	RateLimit   ratelimit.Config   `mapstructure:"rate_limit"`
	Idempotency idempotency.Config `mapstructure:"idempotency"`
}

// Defaults are the settings an empty configuration means.
func Defaults() Config {
	return Config{
		Server: Server{
			Config:       serve.Defaults(),
			MaxBodyBytes: middleware.DefaultMaxBody,
			RateLimit:    ratelimit.Defaults(),
			Idempotency:  idempotency.Defaults(),
		},
		Database:    sql.Defaults(),
		Log:         observe.LogDefaults(),
		Queue:       queue.Defaults(),
		Telemetry:   observe.TelemetryDefaults(),
		Events:      defaultEventsSettings(),
		Audit:       eventsassembly.DefaultAudit(),
		Slack:       eventsassembly.DefaultSlack(),
		Teams:       eventsassembly.DefaultTeams(),
		Secrets:     crypt.Defaults(),
		Expressions: expr.Defaults(),

		ObjectStore: objectstore.Defaults(),
		Auth:        accessassembly.DefaultSettings(),
		Vendors:     vendorsassembly.DefaultSettings(),
		Worker:      workersassembly.DefaultSettings(),
		Run:         runsassembly.DefaultSettings(),
		Runs:        runsassembly.DefaultRuntimeSettings(),
		Registry:    registryassembly.DefaultSettings(),
		State:       stateassembly.DefaultSettings(),
		VCS:         vcsassembly.DefaultSettings(),
		Policy:      defaultPolicy(),
	}
}

// Validate rejects a setting the server could not start with, so a typo fails
// before anything listens rather than as a bind error on one listener.
func (s Server) Validate() error {
	errs := []error{s.Config.Validate()}
	if s.MaxBodyBytes <= 0 {
		errs = append(errs, fmt.Errorf("%w: server.max_body_bytes must be positive, got %d",
			serve.ErrConfig, s.MaxBodyBytes))
	}
	if err := s.RateLimit.Validate(); err != nil {
		errs = append(errs, fmt.Errorf("%w: server.rate_limit.%w", serve.ErrConfig, err))
	}
	if err := s.Idempotency.Validate(); err != nil {
		errs = append(errs, fmt.Errorf("%w: server.idempotency.%w", serve.ErrConfig, err))
	}
	if s.PublicURL != "" {
		if u, err := url.Parse(
			s.PublicURL,
		); err != nil || (u.Scheme != "https" && u.Scheme != "http") ||
			u.Host == "" || (u.Path != "" && u.Path != "/") || u.User != nil ||
			u.RawQuery != "" ||
			u.Fragment != "" {
			errs = append(
				errs,
				fmt.Errorf("%w: server.public_url %q is not an http or https origin",
					serve.ErrConfig, s.PublicURL),
			)
		}
	}
	return errors.Join(errs...)
}

// RequirePublicURL fails when server.public_url is unset, which the modes
// that serve the API cannot run without.
func (s Server) RequirePublicURL() error {
	if s.PublicURL == "" {
		return fmt.Errorf("%w: server.public_url is required to serve the API", serve.ErrConfig)
	}
	return nil
}

// ConfigFlag names the YAML file. It is not a setting, so it is never bound.
const ConfigFlag = "config"

// settingFlags maps each setting flag to its configuration key. Only these
// are bound to viper: --config and --help are not settings, and
// UnmarshalExact would reject them as unknown keys. ServeFlags defines all
// of them; a command with fewer, such as migrate, binds those it has.
var settingFlags = map[string]string{
	"listen":           "server.listen",
	"admin-listen":     "server.admin_listen",
	"shutdown-timeout": "server.shutdown.timeout",
	"log-level":        "log.level",
}

// ServeFlags adds the flags of the process modes that serve the API to fs.
func ServeFlags(fs *pflag.FlagSet) {
	d := serve.Defaults()
	FileFlag(fs)
	fs.String("listen", d.Listen, "API listener address (server.listen)")
	fs.String(
		"admin-listen",
		d.AdminListen,
		"admin listener address for the probes (server.admin_listen)",
	)
	fs.Duration("shutdown-timeout", d.Shutdown.Timeout,
		"how long in-flight requests may take to finish on shutdown (server.shutdown.timeout)")
	LogFlags(fs)
}

// AdminFlags adds the flags of a process mode that serves only the admin
// listener, such as scheduler, to fs.
func AdminFlags(fs *pflag.FlagSet) {
	d := serve.Defaults()
	FileFlag(fs)
	fs.String(
		"admin-listen",
		d.AdminListen,
		"admin listener address for the probes (server.admin_listen)",
	)
	fs.Duration("shutdown-timeout", d.Shutdown.Timeout,
		"how long in-flight requests may take to finish on shutdown (server.shutdown.timeout)")
	LogFlags(fs)
}

// LogFlags adds --log-level to fs.
func LogFlags(fs *pflag.FlagSet) {
	fs.String("log-level", observe.LogDefaults().Level, "debug, info, warn or error (log.level)")
}

// FileFlag adds only --config, for a command that takes its settings from
// the file and the environment.
func FileFlag(fs *pflag.FlagSet) {
	fs.String(ConfigFlag, "", "YAML configuration file")
}

// Load decodes the settings with flag > environment > file precedence. Viper
// ranks a changed flag above the environment and the file, and a flag left
// at its default below both, which is that order.
func Load(fs *pflag.FlagSet) (*Config, error) {
	v := viper.New()
	for name, key := range settingFlags {
		if f := fs.Lookup(name); f != nil {
			// BindPFlag fails only on a nil flag.
			_ = v.BindPFlag(key, f)
		}
	}
	v.SetEnvPrefix("INFRAWEAVE")
	// A queue's name may hold a hyphen, as vcs-inbox does, which no
	// environment variable name can.
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_", "-", "_"))
	// Each key's variable is bound by name rather than through
	// AutomaticEnv, under which INFRAWEAVE_SECRETS_KEK, the local KEK,
	// would hide every key below secrets.kek.
	bindEnv(v, reflect.TypeFor[Config](), "")
	if file, _ := fs.GetString(ConfigFlag); file != "" {
		v.SetConfigFile(file)
		v.SetConfigType("yaml")
		if err := v.ReadInConfig(); err != nil {
			return nil, fmt.Errorf("read config: %w", err)
		}
	}
	// Decoding over the defaults leaves every key no flag, variable or file
	// sets at its default; a flag's own default is the same value.
	c := Defaults()
	if err := v.UnmarshalExact(&c); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	c.Secrets.KEK.Local.Key = os.Getenv(kek.Env)
	if err := errors.Join(
		c.Server.Validate(),
		c.Database.Validate(),
		c.Log.Validate(),
		c.Telemetry.Validate(),
		c.Queue.Validate(),
		c.Events.Validate(),
		c.Audit.Validate(),
		c.Slack.Validate(),
		c.Teams.Validate(),
		c.Secrets.Validate(),
		c.Expressions.Validate(),
		c.ObjectStore.Validate(),
		c.Auth.Validate(),
		c.Features.Validate(),
		c.Vendors.Validate(),
		c.Worker.Validate(),
		c.Run.Validate(),
		c.Runs.Validate(),
		c.Registry.Validate(),
		c.State.Validate(),
		c.Cloud.Validate(),
		c.VCS.Validate(),
		c.Policy.Validate(),
		c.liveness(),
	); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	return &c, nil
}

// liveness rejects a run.lost_after no greater than worker.offline_after,
// which would fail a worker's run before the worker is even offline.
//
// ref: decision 0008 § "Liveness: offline workers and lost runs"
func (c Config) liveness() error {
	if c.Run.LostAfter <= c.Worker.OfflineAfter {
		return fmt.Errorf("%w: run.lost_after %s is not greater than worker.offline_after %s",
			runsassembly.ErrConfig, c.Run.LostAfter, c.Worker.OfflineAfter)
	}
	return nil
}

// bindEnv binds the variable of every key of t, the mapstructure tags of its
// leaf fields, so a key no flag or file names still reads its variable. A
// squashed field's keys sit at its parent's level, and a field tagged "-"
// is no key.
func bindEnv(v *viper.Viper, t reflect.Type, prefix string) {
	for i := range t.NumField() {
		f := t.Field(i)
		tag := f.Tag.Get("mapstructure")
		if tag == "-" {
			continue
		}
		if tag == ",squash" {
			bindEnv(v, f.Type, prefix)
			continue
		}
		key := prefix + tag
		if f.Type.Kind() == reflect.Struct {
			bindEnv(v, f.Type, key+".")
			continue
		}
		// BindEnv fails only when given no key.
		_ = v.BindEnv(key)
	}
}

// LoadKEK decodes file, a YAML mapping of the keys under secrets.kek, as
// infraweave secrets rewrap --to reads the KEK it rewraps to. It decodes
// strictly over kek.Defaults, as Load does, and reads no flag or
// environment variable: the variables name the KEK the process runs with,
// not the one it moves to.
func LoadKEK(file string) (kek.Config, error) {
	v := viper.New()
	v.SetConfigFile(file)
	v.SetConfigType("yaml")
	if err := v.ReadInConfig(); err != nil {
		return kek.Config{}, fmt.Errorf("read KEK settings: %w", err)
	}
	c := kek.Defaults()
	if err := v.UnmarshalExact(&c); err != nil {
		return kek.Config{}, fmt.Errorf("KEK settings: %w", err)
	}
	if err := c.Validate(); err != nil {
		return kek.Config{}, fmt.Errorf("KEK settings: %w", err)
	}
	return c, nil
}
