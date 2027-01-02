package config

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/pflag"

	"github.com/weaveplatform/infraweave/internal/platform/crypt/kek"
	"github.com/weaveplatform/infraweave/internal/platform/expr"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/middleware/ratelimit"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/serve"
	"github.com/weaveplatform/infraweave/internal/platform/observe"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	runsassembly "github.com/weaveplatform/infraweave/internal/runs/assembly"
)

// loadArgs parses args as the serve process mode does and decodes them.
func loadArgs(t *testing.T, args ...string) (*Config, error) {
	t.Helper()
	fs := pflag.NewFlagSet("serve", pflag.ContinueOnError)
	ServeFlags(fs)
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	return Load(fs)
}

func writeFile(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "infraweave.yaml")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUnitLoadDefaults(t *testing.T) {
	c, err := loadArgs(t)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*c, Defaults()) {
		t.Errorf("defaults %+v, want %+v", *c, Defaults())
	}
}

func TestUnitLoadRejectsRetiredGitHubApp(t *testing.T) {
	file := writeFile(t, "vcs:\n  github_app:\n    app_id: '7'\n")
	if _, err := loadArgs(t, "--config", file); err == nil || !strings.Contains(err.Error(), "github_app") {
		t.Fatalf("retired App setting was not named by strict configuration: %v", err)
	}
}

// TestUnitLoadKeysWithoutFlags checks that a key no flag binds is still set
// by the file and, over it, by the environment.
func TestUnitLoadKeysWithoutFlags(t *testing.T) {
	file := writeFile(t, `
server:
  rate_limit:
    standard:
      rate: 0.5
      burst: 7
    expensive:
      burst: 2
    disabled_callers: ["192.0.2.1"]
  idempotency:
    ttl: 1h
`)
	t.Setenv("INFRAWEAVE_SERVER_RATE_LIMIT_EXPENSIVE_BURST", "3")
	t.Setenv("INFRAWEAVE_SERVER_RATE_LIMIT_DISABLED_CALLERS", "192.0.2.1,198.51.100.7")
	c, err := loadArgs(t, "--config", file)
	if err != nil {
		t.Fatal(err)
	}
	want := Defaults().Server
	want.RateLimit = ratelimit.Config{
		Standard:        ratelimit.Limit{Rate: 0.5, Burst: 7},
		Expensive:       ratelimit.Limit{Rate: want.RateLimit.Expensive.Rate, Burst: 3},
		DisabledCallers: []string{"192.0.2.1", "198.51.100.7"},
	}
	want.Idempotency.TTL = time.Hour
	if !reflect.DeepEqual(c.Server, want) {
		t.Errorf("got %+v, want %+v", c.Server, want)
	}
	t.Setenv("INFRAWEAVE_SERVER_IDEMPOTENCY_TTL", "2h")
	if c, err := loadArgs(t); err != nil || c.Server.Idempotency.TTL != 2*time.Hour {
		t.Errorf("the environment alone: %+v %v", c, err)
	}
}

// TestUnitLoadQueue checks the queue section from the file and, for a queue
// whose name holds a hyphen, from the environment.
func TestUnitLoadQueue(t *testing.T) {
	file := writeFile(t, `
queue:
  lease: 1m
  queues:
    events:
      workers: 2
    vcs-inbox:
      workers: 1
`)
	t.Setenv("INFRAWEAVE_QUEUE_QUEUES_VCS_INBOX_WORKERS", "6")
	c, err := loadArgs(t, "--config", file)
	if err != nil {
		t.Fatal(err)
	}
	if c.Events.Retention != 72*time.Hour {
		t.Errorf("events.retention %s, want the default", c.Events.Retention)
	}
	if c.Events.Notifications.Retention != 336*time.Hour {
		t.Errorf("events.notifications.retention %s, want two weeks", c.Events.Notifications.Retention)
	}
	if c.Audit.Retention != 720*time.Hour {
		t.Errorf("audit.retention %s, want 30 days", c.Audit.Retention)
	}
	if c.Audit.Webhook.MaxAttempts != 20 {
		t.Errorf("audit.webhook.max_attempts %d, want 20", c.Audit.Webhook.MaxAttempts)
	}
	if c.Audit.Destination.MaxAttempts != 20 {
		t.Errorf("audit.destination.max_attempts %d, want 20", c.Audit.Destination.MaxAttempts)
	}
	if c.Events.WorkerUsage.Limit != 0 || c.Events.WorkerUsage.Percentile != 95 {
		t.Errorf("events.worker_usage %+v, want no limit at the 95th percentile", c.Events.WorkerUsage)
	}
	if c.Queue.Lease != time.Minute || c.Queue.Workers(queue.Events) != 2 ||
		c.Queue.Workers(queue.VCSInbox) != 6 || c.Queue.Workers(queue.Default) != 8 {
		t.Errorf("queue settings %+v", c.Queue)
	}
}

// TestUnitLoadExpressions checks the expression limits: their defaults,
// the file and the environment over it, and an unknown key refused.
// TestUnitLoadRegistry checks that the largest module archive is 64 MiB
// with no file, loads from the file, is overridden by the environment
// and is refused at 0 or below, naming its key.
//
// ref: decision 0014 § "Settings"
func TestUnitLoadRegistry(t *testing.T) {
	c, err := loadArgs(t)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Registry.Modules.MaxArchiveSize; got != 67108864 {
		t.Errorf("default largest module archive %d, want 67108864", got)
	}
	file := writeFile(t, "registry:\n  modules:\n    max_archive_size: 1048576\n")
	if c, err = loadArgs(t, "--config", file); err != nil {
		t.Fatal(err)
	}
	if got := c.Registry.Modules.MaxArchiveSize; got != 1048576 {
		t.Errorf("largest module archive from the file %d, want 1048576", got)
	}
	t.Setenv("INFRAWEAVE_REGISTRY_MODULES_MAX_ARCHIVE_SIZE", "2097152")
	if c, err = loadArgs(t, "--config", file); err != nil {
		t.Fatal(err)
	}
	if got := c.Registry.Modules.MaxArchiveSize; got != 2097152 {
		t.Errorf("largest module archive from the environment %d, want 2097152", got)
	}
	for _, v := range []string{"0", "-1"} {
		t.Setenv("INFRAWEAVE_REGISTRY_MODULES_MAX_ARCHIVE_SIZE", v)
		if _, err := loadArgs(t); err == nil || !strings.Contains(err.Error(), "registry.modules.max_archive_size") {
			t.Errorf("a largest module archive of %s: %v", v, err)
		}
	}
}

// TestUnitLoadRegistryCAFile checks that the certificate authorities a
// pushed version's tarball fetch trusts are none by default, and are
// named by the file or the environment.
//
// ref: decision 0014 § "Constraints"
func TestUnitLoadRegistryCAFile(t *testing.T) {
	c, err := loadArgs(t)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Registry.Modules.CAFile; got != "" {
		t.Errorf("default tarball CA file %q, want none", got)
	}
	file := writeFile(t, "registry:\n  modules:\n    ca_file: /etc/infraweave/registry-ca.pem\n")
	if c, err = loadArgs(t, "--config", file); err != nil {
		t.Fatal(err)
	}
	if got := c.Registry.Modules.CAFile; got != "/etc/infraweave/registry-ca.pem" {
		t.Errorf("tarball CA file from the file %q", got)
	}
	t.Setenv("INFRAWEAVE_REGISTRY_MODULES_CA_FILE", "/run/ca.pem")
	if c, err = loadArgs(t, "--config", file); err != nil {
		t.Fatal(err)
	}
	if got := c.Registry.Modules.CAFile; got != "/run/ca.pem" {
		t.Errorf("tarball CA file from the environment %q", got)
	}
}

// TestUnitLoadRegistryDownload checks that a module download's signed URL
// lives 10 minutes with no file and a provider file's 1 minute, and that
// each is set by the environment, leaving the other, and refused at 0 or
// below, naming its key.
//
// ref: decision 0014 § "Signed file URLs"
func TestUnitLoadRegistryDownload(t *testing.T) {
	for _, s := range []struct {
		variable, key  string
		module, plugin time.Duration
	}{
		{"INFRAWEAVE_REGISTRY_DOWNLOAD_URL_TTL", "registry.download.url_ttl", 5 * time.Minute, time.Minute},
		{"INFRAWEAVE_REGISTRY_DOWNLOAD_PROVIDER_URL_TTL", "registry.download.provider_url_ttl", 10 * time.Minute, 5 * time.Minute},
	} {
		t.Run(s.key, func(t *testing.T) {
			lifetimes := func(when string, module, plugin time.Duration) {
				t.Helper()
				c, err := loadArgs(t)
				if err != nil {
					t.Fatal(err)
				}
				if d := c.Registry.Download; d.URLTTL != module || d.ProviderURLTTL != plugin {
					t.Errorf("%s a module's URL lives %s and a provider file's %s, want %s and %s", when,
						d.URLTTL, d.ProviderURLTTL, module, plugin)
				}
			}
			lifetimes("by default", 10*time.Minute, time.Minute)
			t.Setenv(s.variable, "5m")
			lifetimes("from the environment", s.module, s.plugin)
			for _, v := range []string{"0s", "-1m"} {
				t.Setenv(s.variable, v)
				if _, err := loadArgs(t); err == nil || !strings.Contains(err.Error(), s.key) {
					t.Errorf("%s of %s: %v", s.key, v, err)
				}
			}
		})
	}
}

// TestUnitLoadRegistryDownloadMode checks that a download hands out the
// object store's URL with no file, takes proxy from the environment and
// refuses any other mode, naming its key and the two modes.
//
// ref: decision 0014 § "Signed file URLs"
func TestUnitLoadRegistryDownloadMode(t *testing.T) {
	c, err := loadArgs(t)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Registry.Download.Mode; got != "presigned" {
		t.Errorf("default download mode %q, want presigned", got)
	}
	t.Setenv("INFRAWEAVE_REGISTRY_DOWNLOAD_MODE", "proxy")
	if c, err = loadArgs(t); err != nil {
		t.Fatal(err)
	}
	if got := c.Registry.Download.Mode; got != "proxy" {
		t.Errorf("download mode from the environment %q, want proxy", got)
	}
	for _, v := range []string{"direct", "Proxy"} {
		t.Setenv("INFRAWEAVE_REGISTRY_DOWNLOAD_MODE", v)
		if _, err := loadArgs(t); err == nil || !strings.Contains(err.Error(), "registry.download.mode") ||
			!strings.Contains(err.Error(), "presigned") || !strings.Contains(err.Error(), "proxy") {
			t.Errorf("a download mode of %q: %v", v, err)
		}
	}
}

func TestUnitLoadExpressions(t *testing.T) {
	c, err := loadArgs(t)
	if err != nil {
		t.Fatal(err)
	}
	if c.Expressions != expr.Defaults() || c.Expressions.CostLimit != 1_000_000 ||
		c.Expressions.Timeout != time.Second || c.Expressions.MaxSource != 16<<10 ||
		c.Expressions.MaxResult != 1<<20 {
		t.Errorf("default expressions %+v", c.Expressions)
	}
	file := writeFile(t, `
expressions:
  cost_limit: 5000
  timeout: 250ms
  max_source: 2048
  max_result: 4096
`)
	t.Setenv("INFRAWEAVE_EXPRESSIONS_TIMEOUT", "2s")
	if c, err = loadArgs(t, "--config", file); err != nil {
		t.Fatal(err)
	}
	want := expr.Config{CostLimit: 5000, Timeout: 2 * time.Second, MaxSource: 2048, MaxResult: 4096}
	if c.Expressions != want {
		t.Errorf("expressions %+v, want %+v", c.Expressions, want)
	}
	if _, err := loadArgs(t, "--config", writeFile(t, "expressions:\n  depth: 3\n")); err == nil ||
		!strings.Contains(err.Error(), "depth") {
		t.Errorf("an unknown expressions key: %v", err)
	}
}

func TestUnitLoadFeatures(t *testing.T) {
	file := writeFile(t, "features:\n  disabled: [ai-integrations, scans]\n")
	c, err := loadArgs(t, "--config", file)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.Features.Disabled, []string{"ai-integrations", "scans"}) {
		t.Errorf("features.disabled %v", c.Features.Disabled)
	}
	t.Setenv("INFRAWEAVE_FEATURES_DISABLED", "intent,scans")
	if c, err = loadArgs(t, "--config", file); err != nil ||
		!slices.Equal(c.Features.Disabled, []string{"intent", "scans"}) {
		t.Errorf("features.disabled from the environment %v, %v", c.Features.Disabled, err)
	}
}

// The connection string has no flag, so it never shows in a process listing;
// the environment sets it over the file.
func TestUnitLoadDatabase(t *testing.T) {
	file := writeFile(t, `
database:
  url: postgres://file@db.example/infraweave
  max_conns: 5
  statement_timeout: 10s
`)
	const url = "postgres://env@db.example/infraweave"
	t.Setenv("INFRAWEAVE_DATABASE_URL", url)
	t.Setenv("INFRAWEAVE_DATABASE_IDLE_IN_TRANSACTION_TIMEOUT", "2m")
	c, err := loadArgs(t, "--config", file)
	if err != nil {
		t.Fatal(err)
	}
	want := Defaults().Database
	want.URL, want.MaxConns = url, 5
	want.StatementTimeout, want.IdleInTransactionTimeout = 10*time.Second, 2*time.Minute
	if c.Database != want {
		t.Errorf("got %+v, want %+v", c.Database, want)
	}
}

func TestUnitLoadPrecedence(t *testing.T) {
	file := writeFile(t, `
server:
  listen: ":1001"
  admin_listen: ":1002"
  shutdown:
    timeout: 1s
`)
	t.Setenv("INFRAWEAVE_SERVER_ADMIN_LISTEN", ":2002")
	t.Setenv("INFRAWEAVE_SERVER_SHUTDOWN_TIMEOUT", "2s")
	c, err := loadArgs(t, "--config", file, "--shutdown-timeout", "3s")
	if err != nil {
		t.Fatal(err)
	}
	// listen: the file alone; admin_listen: the environment over the file;
	// timeout: the flag over both.
	if c.Server.Listen != ":1001" || c.Server.AdminListen != ":2002" ||
		c.Server.Shutdown.Timeout != 3*time.Second {
		t.Errorf("got %+v", c.Server)
	}
}

// TestUnitLoadLiveness checks that the worker and run liveness settings,
// the run timers and the sample retention decode from the file and, over
// it, the environment, and that the timers default to the runs domain's.
func TestUnitLoadLiveness(t *testing.T) {
	if got := Defaults().Run.Timers; got != runsassembly.DefaultSettings().Timers {
		t.Errorf("default run.timers %+v", got)
	}
	t.Setenv("INFRAWEAVE_RUN_LOST_AFTER", "2h")
	t.Setenv("INFRAWEAVE_RUN_TIMERS_MAX_AGE", "1000h")
	t.Setenv("INFRAWEAVE_WORKER_SAMPLES_RETENTION", "72h")
	c, err := loadArgs(t, "--config", writeFile(t, `
worker:
  offline_after: 5m
  samples:
    retention: 24h
run:
  lost_after: 90m
  preparing_timeout_default: 10m
  timers:
    pickup_proposed: 24h
    max_age: 500h
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Worker.OfflineAfter != 5*time.Minute || c.Run.LostAfter != 2*time.Hour ||
		c.Run.PreparingTimeoutDefault != 10*time.Minute ||
		c.Worker.Samples.Retention != 72*time.Hour {
		t.Errorf("worker %+v, run %+v", c.Worker, c.Run)
	}
	want := runsassembly.DefaultSettings().Timers
	want.PickupProposed, want.MaxAge = 24*time.Hour, 1000*time.Hour
	if c.Run.Timers != want {
		t.Errorf("run.timers %+v, want %+v", c.Run.Timers, want)
	}
}

// TestUnitLoadState checks that state.max_size is 512 MiB and
// state.noncurrent_retention 2160h by default, that each decodes from the
// file and, over it, the environment, and that a retention of 0, which
// keeps every version, decodes as a duration or as a number.
func TestUnitLoadState(t *testing.T) {
	if got := Defaults().State; got.MaxSize != 512<<20 ||
		got.NoncurrentRetention != 2160*time.Hour {
		t.Errorf("default state %+v", got)
	}
	t.Setenv("INFRAWEAVE_STATE_MAX_SIZE", "2048")
	t.Setenv("INFRAWEAVE_STATE_NONCURRENT_RETENTION", "720h")
	c, err := loadArgs(t, "--config",
		writeFile(t, "state:\n  max_size: 1024\n  noncurrent_retention: 1h\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.State.MaxSize != 2048 || c.State.NoncurrentRetention != 720*time.Hour {
		t.Errorf("state %+v, want the environment's 2048 and 720h", c.State)
	}
	t.Setenv("INFRAWEAVE_STATE_NONCURRENT_RETENTION", "")
	for _, tc := range []struct {
		file string
		want time.Duration
	}{{"noncurrent_retention: 1h", time.Hour}, {"noncurrent_retention: 0", 0}} {
		c, err := loadArgs(t, "--config", writeFile(t, "state:\n  "+tc.file+"\n"))
		if err != nil {
			t.Fatal(err)
		}
		if c.State.NoncurrentRetention != tc.want {
			t.Errorf("%s decoded as %s", tc.file, c.State.NoncurrentRetention)
		}
	}
}

func TestUnitLoadRejects(t *testing.T) {
	cases := []struct {
		name string
		file string
		args []string
		want string
	}{
		{"unknown key", "server:\n  listn: \":1\"\n", nil, "listn"},
		{"unknown section", "storage:\n  bucket: x\n", nil, "storage"},
		{"unknown features key", "features:\n  enabled: [scans]\n", nil, "enabled"},
		{"invalid listener", "", []string{"--listen", "nowhere"}, "server.listen"},
		{
			"invalid admin listener",
			"server:\n  admin_listen: \":99999\"\n",
			nil,
			"server.admin_listen",
		},
		{"bad duration", "server:\n  shutdown:\n    timeout: soon\n", nil, "timeout"},
		{
			"unknown rate-limit key",
			"server:\n  rate_limit:\n    standard:\n      per_minute: 5\n",
			nil,
			"per_minute",
		},
		{
			"empty bucket",
			"server:\n  rate_limit:\n    expensive:\n      burst: 0\n",
			nil,
			"server.rate_limit.expensive",
		},
		{
			"no key lifetime",
			"server:\n  idempotency:\n    ttl: 0s\n",
			nil,
			"server.idempotency.ttl",
		},
		{"not YAML", "server: [\n", nil, "read config"},
		{"unknown telemetry key", "telemetry:\n  vendor: datadog\n", nil, "vendor"},
		{"unknown logs key", "telemetry:\n  logs:\n    level: debug\n", nil, "level"},
		{"unknown logs exporter", "telemetry:\n  logs:\n    exporter: loki\n", nil, "telemetry.logs.exporter"},
		{"unknown metrics exporter", "telemetry:\n  metrics:\n    exporter: statsd\n", nil, "telemetry.metrics.exporter"},
		{"unknown log format", "log:\n  format: xml\n", nil, "log.format"},
		{"unknown log level", "", []string{"--log-level", "loud"}, "log.level"},
		{
			"negative ready delay",
			"server:\n  shutdown:\n    ready_delay: -1s\n",
			nil,
			"ready_delay",
		},
		{"unknown database key", "database:\n  host: db\n", nil, "host"},
		{"unknown queue", "queue:\n  queues:\n    iot:\n      workers: 1\n", nil, "iot"},
		{"bad queue lease", "queue:\n  lease: 0s\n", nil, "queue.lease"},
		{"a negative worker limit", "events:\n  worker_usage:\n    limit: -1\n", nil, "events.worker_usage.limit"},
		{"no inbox retention", "events:\n  notifications:\n    retention: 0s\n", nil, "events.notifications.retention"},
		{"an audit retention with half a day", "audit:\n  retention: 36h\n", nil, "audit.retention"},
		{"an audit destination without an attempt", "audit:\n  destination:\n    max_attempts: 0\n", nil, "audit.destination.max_attempts"},
		{"an audit webhook without an attempt", "audit:\n  webhook:\n    max_attempts: 0\n", nil, "audit.webhook.max_attempts"},
		{"no percentile", "events:\n  worker_usage:\n    percentile: 0\n", nil, "events.worker_usage.percentile"},
		{"a percentile over 100", "events:\n  worker_usage:\n    percentile: 101\n", nil, "events.worker_usage.percentile"},
		{"no event retention", "events:\n  retention: 0s\n", nil, "events.retention"},
		{"no cost limit", "expressions:\n  cost_limit: 0\n", nil, "expressions.cost_limit"},
		{"no timeout", "expressions:\n  timeout: 0s\n", nil, "expressions.timeout"},
		{"no source size", "expressions:\n  max_source: 0\n", nil, "expressions.max_source"},
		{"no result size", "expressions:\n  max_result: -1\n", nil, "expressions.max_result"},
		{"unknown migrate mode", "database:\n  migrate: never\n", nil, "database.migrate"},
		{"unknown IAM provider", "database:\n  iam_auth: ibm\n", nil, "database.iam_auth"},
		{
			"IAM token without TLS",
			"database:\n  url: postgres://iw@db/x?sslmode=disable\n  iam_auth: aws\n",
			nil,
			"database.url's sslmode",
		},
		{"no database connections", "database:\n  max_conns: 0\n", nil, "database.max_conns"},
		{
			"replica without a primary",
			"database:\n  read_url: postgres://db/x\n",
			nil,
			"needs database.url",
		},
		{"no body bound", "server:\n  max_body_bytes: 0\n", nil, "server.max_body_bytes"},
		{"no write timeout", "server:\n  timeouts:\n    write: 0s\n", nil, "server.timeouts.write"},
		{"unknown timeout", "server:\n  timeouts:\n    body: 1s\n", nil, "body"},
		{
			"public URL with a path",
			"server:\n  public_url: https://iw.example.com/api\n",
			nil,
			"server.public_url",
		},
		{
			"public URL without a scheme",
			"server:\n  public_url: iw.example.com\n",
			nil,
			"server.public_url",
		},
		{
			"no API token lifetime",
			"auth:\n  tokens:\n    api:\n      ttl: 0s\n",
			nil,
			"auth.tokens.api.ttl",
		},
		{"unknown token kind", "auth:\n  tokens:\n    browser:\n      ttl: 1h\n", nil, "browser"},
		{
			"unknown signing backend",
			"auth:\n  signing:\n    backend: hsm\n",
			nil,
			"auth.signing.backend",
		},
		{
			"unknown rotation",
			"auth:\n  signing:\n    rotation: weekly\n",
			nil,
			"auth.signing.rotation",
		},
		{"relative issuer", "auth:\n  api_issuer: /iss\n", nil, "auth.api_issuer"},
		{
			"unknown federation algorithm",
			"auth:\n  federation:\n    algorithm: RS512\n",
			nil,
			"auth.federation.algorithm",
		},
		{
			"federation issuer with a query",
			"auth:\n  federation:\n    issuer: https://iw.example.com/?a=1\n",
			nil,
			"auth.federation.issuer",
		},
		{
			"kms without federation keys",
			"auth:\n  signing:\n    backend: kms\n    kms_keys:\n      - {provider: vault, ref: transit/s/1}\n",
			nil,
			"auth.federation.kms_keys is required by auth.signing.backend kms",
		},
		{"short poll hold", "worker:\n  poll_timeout_max: 1s\n", nil, "worker.poll_timeout_max"},
		{
			"offline within a held poll",
			"worker:\n  offline_after: 2m\n",
			nil,
			"worker.offline_after 2m0s is not greater than worker.poll_timeout_max 2m0s",
		},
		{
			"short sample retention",
			"worker:\n  samples:\n    retention: 30s\n",
			nil,
			"worker.samples.retention 30s is under 1m0s",
		},
		{
			"lost before offline",
			"run:\n  lost_after: 3m\n",
			nil,
			"run.lost_after 3m0s is not greater than worker.offline_after 3m0s",
		},
		{
			"short preparing timeout",
			"run:\n  preparing_timeout_default: 500ms\n",
			nil,
			"run.preparing_timeout_default",
		},
		{
			"short timer",
			"run:\n  timers:\n    unconfirmed: 30s\n",
			nil,
			"run.timers.unconfirmed 30s is under 1m0s",
		},
		{"unknown timer", "run:\n  timers:\n    forever: 1h\n", nil, "forever"},
		{"no state bound", "state:\n  max_size: 0\n", nil, "state.max_size"},
		{
			"negative retention",
			"state:\n  noncurrent_retention: -1h\n",
			nil,
			"state.noncurrent_retention",
		},
		{
			"retention not a duration",
			"state:\n  noncurrent_retention: ninety\n",
			nil,
			"'state.noncurrent_retention' time: invalid duration",
		},
		{"unknown state key", "state:\n  retention: 1h\n", nil, "retention"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := tc.args
			if tc.file != "" {
				args = append(args, "--config", writeFile(t, tc.file))
			}
			_, err := loadArgs(t, args...)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want an error naming %q", err, tc.want)
			}
		})
	}
}

func TestUnitLoadMissingFile(t *testing.T) {
	if _, err := loadArgs(t, "--config", filepath.Join(t.TempDir(), "absent.yaml")); err == nil {
		t.Error("a missing --config file was accepted")
	}
}

// TestUnitLoadUnboundFlag checks that ServeFlags defines every settingFlags
// entry, which renaming a flag would break, and that a command with fewer
// flags loads.
func TestUnitLoadUnboundFlag(t *testing.T) {
	fs := pflag.NewFlagSet("serve", pflag.ContinueOnError)
	ServeFlags(fs)
	for name := range settingFlags {
		if fs.Lookup(name) == nil {
			t.Errorf("ServeFlags does not define --%s", name)
		}
	}

	// migrate takes --config only; the file and the environment still set
	// every key.
	fs = pflag.NewFlagSet("migrate", pflag.ContinueOnError)
	FileFlag(fs)
	t.Setenv("INFRAWEAVE_SERVER_LISTEN", ":1001")
	if err := fs.Parse(
		[]string{"--config", writeFile(t, "database:\n  migrate: check\n")},
	); err != nil {
		t.Fatal(err)
	}
	c, err := Load(fs)
	if err != nil || c.Server.Listen != ":1001" || c.Database.Migrate != "check" {
		t.Errorf("Load = %+v, %v", c, err)
	}

	// scheduler has no API listener, so no --listen.
	fs = pflag.NewFlagSet("scheduler", pflag.ContinueOnError)
	AdminFlags(fs)
	if fs.Lookup("listen") != nil {
		t.Error("AdminFlags defines --listen")
	}
	t.Setenv("INFRAWEAVE_LOG_FORMAT", "text")
	if err := fs.Parse([]string{"--admin-listen", ":1002", "--log-level", "debug"}); err != nil {
		t.Fatal(err)
	}
	c, err = Load(fs)
	if err != nil || c.Server.AdminListen != ":1002" ||
		c.Log != (observe.LogConfig{Format: "text", Level: "debug"}) {
		t.Errorf("Load = %+v, %v", c, err)
	}
}

func TestUnitServerValidate(t *testing.T) {
	if err := Defaults().Server.Validate(); err != nil {
		t.Fatalf("defaults: %v", err)
	}
	cases := []struct {
		name string
		edit func(*Server)
		want string
	}{
		{"no port", func(s *Server) { s.Listen = "localhost" }, `server.listen "localhost"`},
		{
			"empty bucket",
			func(s *Server) { s.RateLimit.Expensive.Burst = 0 },
			"server.rate_limit.expensive: rate must be positive",
		},
		{
			"no key lifetime",
			func(s *Server) { s.Idempotency.TTL = 0 },
			"server.idempotency.ttl must be positive",
		},
		{
			"a negative body bound",
			func(s *Server) { s.MaxBodyBytes = -1 },
			"server.max_body_bytes must be positive, got -1",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := Defaults().Server
			tc.edit(&s)
			err := s.Validate()
			if !errors.Is(err, serve.ErrConfig) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("got %v, want an invalid configuration naming %q", err, tc.want)
			}
		})
	}
}

// TestUnitLoadAuth checks that each auth setting and server.public_url
// override their defaults from the file and the environment.
func TestUnitLoadAuth(t *testing.T) {
	file := writeFile(t, `
server:
  public_url: https://iw.example.com
auth:
  api_issuer: https://issuer.example.com
  tokens:
    api:
      ttl: 2h
  signing:
    rotation: manual
  federation:
    issuer: https://iw.example.com/federation
    jwks_uri: https://keys.example.com/jwks
    audience: iw.example.com
    algorithm: PS256
`)
	t.Setenv("INFRAWEAVE_AUTH_TOKENS_API_TTL", "3h")
	t.Setenv("INFRAWEAVE_AUTH_TOKENS_FEDERATION_TTL", "20m")
	t.Setenv("INFRAWEAVE_AUTH_FEDERATION_ALGORITHM", "ES256")
	c, err := loadArgs(t, "--config", file)
	if err != nil {
		t.Fatal(err)
	}
	auth := c.Auth
	if c.Server.PublicURL != "https://iw.example.com" ||
		auth.APIIssuer != "https://issuer.example.com" || auth.Tokens.API.TTL != 3*time.Hour ||
		auth.Signing.Rotation != "manual" || auth.Signing.Backend != "local" {
		t.Errorf("auth = %+v, public URL %q", c.Auth, c.Server.PublicURL)
	}
	if f := auth.Federation; f.Issuer != "https://iw.example.com/federation" ||
		f.JWKSURI != "https://keys.example.com/jwks" || f.Audience != "iw.example.com" ||
		f.Algorithm != "ES256" || auth.Tokens.Federation.TTL != 20*time.Minute {
		t.Errorf("auth.federation = %+v, federation ttl %s", f, auth.Tokens.Federation.TTL)
	}
	if d := Defaults().Auth; d.Federation.Algorithm != "RS256" || d.Tokens.Federation.TTL != time.Hour {
		t.Errorf("federation defaults = %+v, %s; want RS256 and an hour", d.Federation, d.Tokens.Federation.TTL)
	}
	if err := c.Server.RequirePublicURL(); err != nil {
		t.Error(err)
	}
	if err := Defaults().Server.RequirePublicURL(); !errors.Is(err, serve.ErrConfig) {
		t.Errorf("RequirePublicURL with none = %v, want ErrConfig", err)
	}
}

// TestUnitLoadSecrets checks that INFRAWEAVE_SECRETS_KEK supplies the
// local KEK without hiding the secrets.kek keys the file and the other
// variables set, and that no file can set the KEK itself.
func TestUnitLoadSecrets(t *testing.T) {
	file := writeFile(t, `
secrets:
  kek:
    provider: local
`)
	t.Setenv("INFRAWEAVE_SECRETS_KEK", "a2V5")
	c, err := loadArgs(t, "--config", file)
	if err != nil {
		t.Fatal(err)
	}
	if c.Secrets.KEK.Provider != "local" || c.Secrets.KEK.Local.Key != "a2V5" {
		t.Errorf("secrets %+v", c.Secrets)
	}

	t.Setenv("INFRAWEAVE_SECRETS_KEK", "")
	t.Setenv("INFRAWEAVE_SECRETS_KEK_PROVIDER", "local")
	t.Setenv("INFRAWEAVE_SECRETS_KEK_LOCAL_KEY_FILE", "/run/secrets/kek")
	c, err = loadArgs(t)
	if err != nil {
		t.Fatal(err)
	}
	if c.Secrets.KEK.Provider != "local" || c.Secrets.KEK.Local.KeyFile != "/run/secrets/kek" {
		t.Errorf("secrets from the environment %+v", c.Secrets)
	}

	for name, body := range map[string]string{
		"a key in the file": "secrets:\n  kek:\n    local:\n      key: a2V5\n",
		"unknown provider":  "secrets:\n  kek:\n    provider: rot13\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("INFRAWEAVE_SECRETS_KEK_PROVIDER", "")
			t.Setenv("INFRAWEAVE_SECRETS_KEK_LOCAL_KEY_FILE", "")
			if _, err := loadArgs(t, "--config", writeFile(t, body)); err == nil {
				t.Error("accepted")
			}
		})
	}
}

// TestUnitLoadObjectStore checks the objectstore keys from the file and
// the environment, a store's hyphenated retention key among them, and
// that Load refuses a setting objectstore refuses, a retention on states
// or modules from the file or the environment among them.
func TestUnitLoadObjectStore(t *testing.T) {
	file := writeFile(t, `
objectstore:
  driver: s3
  s3:
    bucket: infraweave-objects
    region: eu-west-1
    encryption: kms
    kms_key_id: alias/infraweave
  buckets:
    states: infraweave-states
  retention:
    inbox: 72h
  part_size: 33554432
  signed_url_ttl: 5m
`)
	t.Setenv("INFRAWEAVE_OBJECTSTORE_RETENTION_RUN_LOGS", "720h")
	c, err := loadArgs(t, "--config", file)
	if err != nil {
		t.Fatal(err)
	}
	o := c.ObjectStore
	if o.Driver != "s3" || o.S3.Bucket != "infraweave-objects" ||
		o.S3.KMSKeyID != "alias/infraweave" {
		t.Errorf("objectstore %+v", o)
	}
	if o.Buckets.States != "infraweave-states" || o.PartSize != 32<<20 ||
		o.SignedURLTTL != 5*time.Minute {
		t.Errorf("objectstore %+v", o)
	}
	if o.Retention.Inbox != 72*time.Hour || o.Retention.RunLogs != 720*time.Hour ||
		o.Retention.Uploads != 24*time.Hour {
		t.Errorf("retention %+v", o.Retention)
	}
	if _, err := loadArgs(
		t,
		"--config",
		writeFile(t, "objectstore:\n  driver: ftp\n"),
	); err == nil ||
		!strings.Contains(err.Error(), "objectstore.driver") {
		t.Errorf("an unknown driver: %v", err)
	}
	for _, store := range []string{"states", "modules"} {
		key := "objectstore.retention." + store
		if _, err := loadArgs(
			t,
			"--config",
			writeFile(t, "objectstore:\n  retention:\n    "+store+": 24h\n"),
		); err == nil || !strings.Contains(err.Error(), key+" must not be set") {
			t.Errorf("%s in the file: %v", key, err)
		}
	}
	t.Setenv("INFRAWEAVE_OBJECTSTORE_RETENTION_STATES", "24h")
	if _, err := loadArgs(t); err == nil ||
		!strings.Contains(err.Error(), "objectstore.retention.states must not be set") {
		t.Errorf("objectstore.retention.states in the environment: %v", err)
	}
}

// TestUnitLoadKEK checks the file infraweave secrets rewrap --to reads:
// the keys under secrets.kek, decoded strictly and validated.
func TestUnitLoadKEK(t *testing.T) {
	c, err := LoadKEK(
		writeFile(t, "provider: vault\nvault:\n  address: http://vault:8200\n  key_name: kek\n"),
	)
	if err != nil || c.Provider != "vault" || c.Vault.Address != "http://vault:8200" ||
		c.Vault.Mount != kek.Defaults().Vault.Mount {
		t.Errorf("LoadKEK: %+v %v", c, err)
	}
	for name, file := range map[string]string{
		"missing":          filepath.Join(t.TempDir(), "none.yaml"),
		"an unknown key":   writeFile(t, "provider: local\nlocal:\n  key: a2V5\n"),
		"invalid settings": writeFile(t, "provider: vault\n"),
	} {
		if _, err := LoadKEK(file); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// TestUnitLoadRegistryProviders checks the limits of a provider
// version's files: a SHA256SUMS file of at most 1 MiB, a platform
// archive of at most 512 MiB and a documentation archive of at most 10 MiB
// with no file, loaded from the file and
// overridden by the environment, and each refused at 0, naming its key.
//
// ref: decision 0014 § "Settings"
func TestUnitLoadRegistryProviders(t *testing.T) {
	c, err := loadArgs(t)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Registry.Providers.MaxSumsSize; got != 1<<20 {
		t.Errorf("default largest SHA256SUMS file %d, want 1048576", got)
	}
	if got := c.Registry.Providers.MaxArchiveSize; got != 512<<20 {
		t.Errorf("default largest platform archive %d, want 536870912", got)
	}
	if got := c.Registry.Providers.MaxDocsSize; got != 10<<20 {
		t.Errorf("default largest documentation archive %d, want 10485760", got)
	}
	file := writeFile(t, "registry:\n  providers:\n    max_sums_size: 2048\n    max_archive_size: 8192\n    max_docs_size: 1024\n")
	if c, err = loadArgs(t, "--config", file); err != nil {
		t.Fatal(err)
	}
	if got := c.Registry.Providers.MaxSumsSize; got != 2048 {
		t.Errorf("largest SHA256SUMS file from the file %d, want 2048", got)
	}
	if got := c.Registry.Providers.MaxArchiveSize; got != 8192 {
		t.Errorf("largest platform archive from the file %d, want 8192", got)
	}
	if got := c.Registry.Providers.MaxDocsSize; got != 1024 {
		t.Errorf("largest documentation archive from the file %d, want 1024", got)
	}
	t.Setenv("INFRAWEAVE_REGISTRY_PROVIDERS_MAX_SUMS_SIZE", "4096")
	if c, err = loadArgs(t, "--config", file); err != nil {
		t.Fatal(err)
	}
	if got := c.Registry.Providers.MaxSumsSize; got != 4096 {
		t.Errorf("largest SHA256SUMS file from the environment %d, want 4096", got)
	}
	t.Setenv("INFRAWEAVE_REGISTRY_PROVIDERS_MAX_SUMS_SIZE", "0")
	if _, err := loadArgs(t); err == nil || !strings.Contains(err.Error(), "registry.providers.max_sums_size") {
		t.Errorf("a largest SHA256SUMS file of 0: %v", err)
	}
	t.Setenv("INFRAWEAVE_REGISTRY_PROVIDERS_MAX_SUMS_SIZE", "")
	t.Setenv("INFRAWEAVE_REGISTRY_PROVIDERS_MAX_ARCHIVE_SIZE", "16384")
	if c, err = loadArgs(t, "--config", file); err != nil {
		t.Fatal(err)
	}
	if got := c.Registry.Providers.MaxArchiveSize; got != 16384 {
		t.Errorf("largest platform archive from the environment %d, want 16384", got)
	}
	t.Setenv("INFRAWEAVE_REGISTRY_PROVIDERS_MAX_ARCHIVE_SIZE", "0")
	if _, err := loadArgs(t); err == nil || !strings.Contains(err.Error(), "registry.providers.max_archive_size") {
		t.Errorf("a largest platform archive of 0: %v", err)
	}
	t.Setenv("INFRAWEAVE_REGISTRY_PROVIDERS_MAX_ARCHIVE_SIZE", "")
	t.Setenv("INFRAWEAVE_REGISTRY_PROVIDERS_MAX_DOCS_SIZE", "2048")
	if c, err = loadArgs(t, "--config", file); err != nil {
		t.Fatal(err)
	}
	if got := c.Registry.Providers.MaxDocsSize; got != 2048 {
		t.Errorf("largest documentation archive from the environment %d, want 2048", got)
	}
	t.Setenv("INFRAWEAVE_REGISTRY_PROVIDERS_MAX_DOCS_SIZE", "0")
	if _, err := loadArgs(t); err == nil || !strings.Contains(err.Error(), "registry.providers.max_docs_size") {
		t.Errorf("a largest documentation archive of 0: %v", err)
	}
}

// TestUnitLoadPublicPoolEgress checks that the IPv6 ranges public workers
// leave from are none by default, load from the file, are overridden by
// the environment, and are refused beside a misspelt key and when not
// canonical, naming the key.
func TestUnitLoadPublicPoolEgress(t *testing.T) {
	ranges := func(args ...string) []string {
		t.Helper()
		c, err := loadArgs(t, args...)
		if err != nil {
			t.Fatal(err)
		}
		return c.Worker.PublicPool.OutgoingIPv6CIDRs
	}
	if got := ranges(); got == nil || len(got) != 0 {
		t.Errorf("default ranges %#v, want an empty list", got)
	}
	file := writeFile(t, "worker:\n  public_pool:\n    outgoing_ipv6_cidrs: [\"2001:db8:1::/48\"]\n")
	if got := ranges("--config", file); !slices.Equal(got, []string{"2001:db8:1::/48"}) {
		t.Errorf("ranges from the file %v", got)
	}
	misspelt := writeFile(t, "worker:\n  public_pool:\n    outgoing_ipv6_cidr: []\n")
	if _, err := loadArgs(t, "--config", misspelt); err == nil || !strings.Contains(err.Error(), "outgoing_ipv6_cidr") {
		t.Errorf("a misspelt key: %v", err)
	}
	t.Setenv("INFRAWEAVE_WORKER_PUBLIC_POOL_OUTGOING_IPV6_CIDRS", "2001:db8:2::/48,2001:db8:3::/48")
	if got := ranges("--config", file); !slices.Equal(got, []string{"2001:db8:2::/48", "2001:db8:3::/48"}) {
		t.Errorf("ranges from the environment %v", got)
	}
	t.Setenv("INFRAWEAVE_WORKER_PUBLIC_POOL_OUTGOING_IPV6_CIDRS", "192.0.2.0/24")
	if _, err := loadArgs(t); err == nil || !strings.Contains(err.Error(), "worker.public_pool.outgoing_ipv6_cidrs") {
		t.Errorf("an IPv4 range: %v", err)
	}
}
