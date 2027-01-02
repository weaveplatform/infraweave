package config_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/spf13/pflag"

	"github.com/weaveplatform/infraweave/internal/agent/config"
	"github.com/weaveplatform/infraweave/internal/platform/observe"
	"github.com/weaveplatform/infraweave/internal/platform/rego"
	"github.com/weaveplatform/infraweave/internal/platform/runnerimages"
)

const keyPEM = "-----BEGIN EC PRIVATE KEY-----\nMHcC\n-----END EC PRIVATE KEY-----\n"

// load parses args as the launcher's flags and loads the configuration
// over the required settings, which the environment holds.
func load(t *testing.T, args ...string) (*config.Config, error) {
	t.Helper()
	t.Setenv("INFRAWEAVE_LAUNCHER_TOKEN", "token")
	t.Setenv("INFRAWEAVE_LAUNCHER_PRIVATE_KEY", keyPEM)
	fs := pflag.NewFlagSet("launcher", pflag.ContinueOnError)
	config.Flags(fs)
	if err := fs.Parse(args); err != nil {
		t.Fatal(err)
	}
	return config.Load(fs)
}

func file(t *testing.T, yaml string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "launcher.yaml")
	if err := os.WriteFile(p, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUnitLoadDefaults(t *testing.T) {
	c, err := load(t)
	if err != nil {
		t.Fatal(err)
	}
	l, d := c.Launcher, config.Defaults().Launcher
	if l.Token != "token" || l.PrivateKey.Reveal() != keyPEM || l.PollTimeout != time.Minute ||
		l.AdminListen != ":9091" || l.DefaultRunnerImage != "" || l.CacheDir != d.CacheDir ||
		l.Log.Level != "info" || l.Metadata != nil || l.StateLockTimeout != 5*time.Minute ||
		l.RunTimeout != 70*time.Minute || l.LogTimeout != 7*time.Minute ||
		l.MaxRequestsPerSecond != 10 || l.MaxRequestsBurst != 100 ||
		l.ToolMirror != "" || l.CAFile != "" {
		t.Fatalf("defaults: %+v", l)
	}
}

func TestUnitVendorRunnerImage(t *testing.T) {
	for _, tt := range []struct{ vendor, want string }{
		{"terraform", runnerimages.Terraform},
		{"terragrunt", runnerimages.Terraform},
		{"opentofu", runnerimages.OpenTofu},
		{"pulumi", runnerimages.Pulumi},
		{"ansible", runnerimages.Ansible},
		{"", runnerimages.Terraform},
	} {
		t.Run(tt.vendor, func(t *testing.T) {
			if got := config.VendorRunnerImage(tt.vendor); got != tt.want {
				t.Errorf("VendorRunnerImage(%q) = %q, want %q", tt.vendor, got, tt.want)
			}
		})
	}
}

func TestUnitLoadRejectsUnknownKeys(t *testing.T) {
	for _, yaml := range []string{
		"launcher:\n  bogus: 1\n",
		"launcher:\n  docker:\n    privileged: true\n",
		"server:\n  listen: :8080\n",
	} {
		_, err := load(t, "--config", file(t, yaml))
		if err == nil || !strings.Contains(err.Error(), "invalid keys") {
			t.Errorf("%q: %v", yaml, err)
		}
	}
	if _, err := load(t, "--config", filepath.Join(t.TempDir(), "none.yaml")); err == nil {
		t.Fatal("a configuration file that does not exist")
	}
}

func TestUnitLoadPrecedence(t *testing.T) {
	f := file(t, `launcher:
  admin_listen: ":7000"
  poll_timeout: 30s
  state_lock_timeout: 90s
  run_timeout: 2h
  log_timeout: 15m
  mask_envs: [AWS_SECRET_ACCESS_KEY, DB_PASSWORD]
  sensitive_output_upload: true
  max_requests_per_second: 12
  max_requests_burst: 120
  tool_mirror: https://mirror.example.com/releases
  ca_file: /etc/infraweave/ca.pem
  metadata:
    zone: a
  whitelist_envs: [ro_TOKEN, wo_TOKEN, TF_PLUGIN_CACHE_DIR]
  docker:
    network: runs
    runner_binary: /opt/linux/infraweave
    extra_mounts: ["/var/cache/plugins:/mnt/plugins:ro"]
    ro_extra_mounts: ["/etc/keys/read.json:/mnt/keys/read.json"]
    wo_extra_mounts: ["/etc/keys/write.json:/mnt/keys/write.json"]
`)
	c, err := load(t, "--config", f)
	if err != nil {
		t.Fatal(err)
	}
	if c.Launcher.AdminListen != ":7000" || c.Launcher.PollTimeout != 30*time.Second ||
		c.Launcher.Docker.Network != "runs" || c.Launcher.Metadata["zone"] != "a" ||
		c.Launcher.Docker.RunnerBinary != "/opt/linux/infraweave" ||
		c.Launcher.StateLockTimeout != 90*time.Second ||
		c.Launcher.RunTimeout != 2*time.Hour || c.Launcher.LogTimeout != 15*time.Minute ||
		!slices.Equal(c.Launcher.MaskEnvs, []string{"AWS_SECRET_ACCESS_KEY", "DB_PASSWORD"}) ||
		c.Launcher.ToolMirror != "https://mirror.example.com/releases" ||
		c.Launcher.CAFile != "/etc/infraweave/ca.pem" || !c.Launcher.SensitiveOutputUpload {
		t.Fatalf("file: %+v", c.Launcher)
	}
	if c.Launcher.MaxRequestsPerSecond != 12 || c.Launcher.MaxRequestsBurst != 120 {
		t.Fatalf("file rate settings: %+v", c.Launcher)
	}
	all, read, write := c.Launcher.Docker.Mounts()
	if !slices.Equal(c.Launcher.WhitelistEnvs, []string{"ro_TOKEN", "wo_TOKEN", "TF_PLUGIN_CACHE_DIR"}) ||
		!slices.Equal(all, []config.Mount{{Source: "/var/cache/plugins", Target: "/mnt/plugins"}}) ||
		!slices.Equal(read, []config.Mount{{Source: "/etc/keys/read.json", Target: "/mnt/keys/read.json"}}) ||
		!slices.Equal(write, []config.Mount{{Source: "/etc/keys/write.json", Target: "/mnt/keys/write.json"}}) {
		t.Fatalf("file inputs: %+v", c.Launcher)
	}

	t.Setenv("INFRAWEAVE_LAUNCHER_ADMIN_LISTEN", ":7001")
	t.Setenv("INFRAWEAVE_LAUNCHER_DOCKER_RUNTIME", "runsc")
	t.Setenv(config.MetadataEnv+"Rack", "7")
	t.Setenv("INFRAWEAVE_LAUNCHER_MASK_ENVS", "TOKEN,_KEY2")
	t.Setenv("INFRAWEAVE_LAUNCHER_LOG_TIMEOUT", "20m")
	t.Setenv("INFRAWEAVE_LAUNCHER_SENSITIVE_OUTPUT_UPLOAD", "false")
	t.Setenv("INFRAWEAVE_LAUNCHER_MAX_REQUESTS_PER_SECOND", "17")
	t.Setenv("INFRAWEAVE_LAUNCHER_MAX_REQUESTS_BURST", "170")
	c, err = load(t, "--config", f)
	if err != nil {
		t.Fatal(err)
	}
	if c.Launcher.AdminListen != ":7001" || c.Launcher.Docker.Runtime != "runsc" ||
		c.Launcher.LogTimeout != 20*time.Minute || c.Launcher.RunTimeout != 2*time.Hour ||
		!slices.Equal(c.Launcher.MaskEnvs, []string{"TOKEN", "_KEY2"}) ||
		c.Launcher.Metadata["zone"] != "a" || c.Launcher.Metadata["Rack"] != "7" ||
		c.Launcher.SensitiveOutputUpload {
		t.Fatalf("environment over file: %+v", c.Launcher)
	}
	if c.Launcher.MaxRequestsPerSecond != 17 || c.Launcher.MaxRequestsBurst != 170 {
		t.Fatalf("environment rate settings: %+v", c.Launcher)
	}

	c, err = load(t, "--config", f, "--admin-listen", ":7002", "--log-level", "debug")
	if err != nil {
		t.Fatal(err)
	}
	if c.Launcher.AdminListen != ":7002" || c.Launcher.Log.Level != "debug" {
		t.Fatalf("flag over environment: %+v", c.Launcher)
	}
}

func TestUnitValidate(t *testing.T) {
	valid := func() config.Launcher {
		l := config.Defaults().Launcher
		l.Token, l.PrivateKey = "token", keyPEM
		return l
	}
	if err := valid().Validate(); err != nil {
		t.Fatal(err)
	}
	many := map[string]string{}
	for i := range config.MaxMetadata + 1 {
		many[strings.Repeat("k", i+1)] = "v"
	}
	for key, edit := range map[string]func(*config.Launcher){
		"launcher.token":                                      func(l *config.Launcher) { l.Token = " " },
		"launcher.private_key":                                func(l *config.Launcher) { l.PrivateKey = "" },
		"launcher.poll_timeout":                               func(l *config.Launcher) { l.PollTimeout = 7500 * time.Millisecond },
		"launcher.cache_dir":                                  func(l *config.Launcher) { l.CacheDir = "" },
		"launcher.state_lock_timeout":                         func(l *config.Launcher) { l.StateLockTimeout = -time.Second },
		"launcher.run_timeout":                                func(l *config.Launcher) { l.RunTimeout = 0 },
		"launcher.log_timeout":                                func(l *config.Launcher) { l.LogTimeout = -time.Minute },
		"launcher.max_requests_per_second":                    func(l *config.Launcher) { l.MaxRequestsPerSecond = 0 },
		"launcher.max_requests_burst":                         func(l *config.Launcher) { l.MaxRequestsBurst = 0 },
		"launcher.mask_envs \"A-B\"":                          func(l *config.Launcher) { l.MaskEnvs = []string{"OK", "A-B"} },
		"launcher.mask_envs \"9X\"":                           func(l *config.Launcher) { l.MaskEnvs = []string{"9X"} },
		"launcher.tool_mirror \"ftp:":                         func(l *config.Launcher) { l.ToolMirror = "ftp://mirror" },
		"launcher.tool_mirror \"https:/":                      func(l *config.Launcher) { l.ToolMirror = "https:///x" },
		"launcher.tool_mirror \"::\"":                         func(l *config.Launcher) { l.ToolMirror = "::" },
		"launcher.telemetry.otlp.endpoint \"collector:4318\"": func(l *config.Launcher) { l.Telemetry.OTLP.Endpoint = "collector:4318" },
		"launcher.telemetry.logs.exporter must be":            func(l *config.Launcher) { l.Telemetry.Logs.Exporter = "loki" },
		"launcher.telemetry.metrics.exporter must be":         func(l *config.Launcher) { l.Telemetry.Metrics.Exporter = "statsd" },
		"launcher.metadata holds":                             func(l *config.Launcher) { l.Metadata = many },
		"launcher.metadata \"\"":                              func(l *config.Launcher) { l.Metadata = map[string]string{"": "v"} },
		"launcher.admin_listen \"9091\"":                      func(l *config.Launcher) { l.AdminListen = "9091" },
		"port must be":                                        func(l *config.Launcher) { l.AdminListen = ":http" },
		"launcher.log":                                        func(l *config.Launcher) { l.Log.Level = "loud" },
		"launcher.whitelist_envs: invalid phase-scoped inputs: \"9X\"": func(l *config.Launcher) {
			l.WhitelistEnvs = []string{"9X"}
		},
		"runner sets": func(l *config.Launcher) { l.WhitelistEnvs = []string{"wo_INFRAWEAVE_API_TOKEN"} },
		"collides":    func(l *config.Launcher) { l.WhitelistEnvs = []string{"TOKEN", "ro_TOKEN"} },
		"launcher.docker.extra_mounts \"relative:/mnt\"": func(l *config.Launcher) {
			l.Docker.ExtraMounts = []string{"relative:/mnt"}
		},
		"launcher.docker.ro_extra_mounts \"/a:/b:rw\"": func(l *config.Launcher) {
			l.Docker.ROExtraMounts = []string{"/a:/b:rw"}
		},
		"launcher.docker.wo_extra_mounts \"/a\"": func(l *config.Launcher) {
			l.Docker.WOExtraMounts = []string{"/a"}
		},
		"launcher.docker extra mounts": func(l *config.Launcher) {
			l.Docker.ExtraMounts = []string{"/a:/mnt/keys"}
			l.Docker.ROExtraMounts = []string{"/b:/mnt/keys/read"}
		},
	} {
		l := valid()
		edit(&l)
		err := l.Validate()
		if !errors.Is(err, config.ErrConfig) || !strings.Contains(err.Error(), key) {
			t.Errorf("%s: %v", key, err)
		}
	}
	for _, name := range []string{"MAX_REQUESTS_PER_SECOND", "MAX_REQUESTS_BURST"} {
		t.Run(name, func(t *testing.T) {
			for _, value := range []string{"1.5", "true"} {
				yaml := "launcher:\n  " + strings.ToLower(name) + ": " + value + "\n"
				if _, err := load(t, "--config", file(t, yaml)); err == nil {
					t.Errorf("%s: %s was accepted", name, value)
				}
			}
			for _, value := range []string{"0", "-1", "not-an-integer"} {
				t.Setenv("INFRAWEAVE_LAUNCHER_"+name, value)
				if _, err := load(t); err == nil {
					t.Errorf("%s=%s was accepted", name, value)
				}
			}
		})
	}
	for _, d := range []time.Duration{time.Second, 3 * time.Minute} {
		l := valid()
		l.PollTimeout = d
		if err := l.Validate(); err == nil {
			t.Errorf("poll_timeout %s", d)
		}
	}
}

func TestUnitKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(path, []byte(keyPEM), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, v := range map[string]string{
		"PEM":           "  " + keyPEM,
		"base64 of PEM": base64.StdEncoding.EncodeToString([]byte(keyPEM)),
		"a path":        path,
	} {
		b, err := config.Launcher{PrivateKey: observe.Secret(v)}.Key()
		if err != nil || strings.TrimSpace(string(b)) != strings.TrimSpace(keyPEM) {
			t.Errorf("%s: %q, %v", name, b, err)
		}
	}
	if _, err := (config.Launcher{PrivateKey: "/nonexistent/key.pem"}).Key(); err == nil {
		t.Fatal("a key file that does not exist")
	}
}

// TestUnitCA checks that launcher.ca_file adds its certificates to the
// system's roots, that an empty one adds none, and that a file that cannot
// be read or holds no certificate fails.
func TestUnitCA(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "private CA"},
		IsCA: true, BasicConstraintsValid: true,
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	good, junk := filepath.Join(dir, "ca.pem"), filepath.Join(dir, "junk.pem")
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.WriteFile(good, ca, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(junk, []byte("no certificate"), 0o600); err != nil {
		t.Fatal(err)
	}

	b, roots, err := config.Launcher{CAFile: good}.CA()
	if err != nil || string(b) != string(ca) {
		t.Fatalf("a CA file: %q, %v", b, err)
	}
	if _, err := cert.Verify(x509.VerifyOptions{Roots: roots}); err != nil {
		t.Fatalf("the roots do not trust the CA: %v", err)
	}
	if b, roots, err := (config.Launcher{}).CA(); b != nil || roots != nil || err != nil {
		t.Fatalf("no CA file: %q, %v, %v", b, roots, err)
	}
	if _, _, err := (config.Launcher{CAFile: filepath.Join(dir, "none.pem")}).CA(); err == nil ||
		!strings.Contains(err.Error(), "read launcher.ca_file") {
		t.Fatalf("a CA file that does not exist: %v", err)
	}
	if _, _, err := (config.Launcher{CAFile: junk}).CA(); !errors.Is(err, config.ErrConfig) {
		t.Fatalf("a CA file with no certificate: %v", err)
	}
}

func TestUnitInitializationPolicyConfiguration(t *testing.T) {
	path := file(t, "launcher:\n  initialization_policy: /worker/policy.rego\n  initialization_policy_engine: REGO_V0\n  initialization_timeout: 30s\n")
	c, err := load(t, "--config", path)
	if err != nil || c.Launcher.InitializationPolicy != "/worker/policy.rego" || c.Launcher.InitializationPolicyEngine != rego.V0 ||
		c.Launcher.InitializationTimeout != 30*time.Second {
		t.Fatalf("policy settings: %+v %v", c, err)
	}
	t.Setenv("INFRAWEAVE_LAUNCHER_INITIALIZATION_TIMEOUT", "15s")
	c, err = load(t, "--config", path)
	if err != nil || c.Launcher.InitializationTimeout != 15*time.Second {
		t.Fatal("policy env precedence")
	}
	for _, value := range []string{"0s", "-1s", "61s"} {
		t.Setenv("INFRAWEAVE_LAUNCHER_INITIALIZATION_TIMEOUT", value)
		if _, err := load(t); !errors.Is(err, config.ErrConfig) {
			t.Fatal(err)
		}
	}
	t.Setenv("INFRAWEAVE_LAUNCHER_INITIALIZATION_TIMEOUT", "1s")
	t.Setenv("INFRAWEAVE_LAUNCHER_INITIALIZATION_POLICY_ENGINE", "REGO_V2")
	if _, err := load(t); !errors.Is(err, config.ErrConfig) {
		t.Fatal(err)
	}
}
