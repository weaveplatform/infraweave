package lab

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
)

// commandSettings runs load on the subcommand at path, parsed from args.
func commandSettings(t *testing.T, path []string, args ...string) (*Config, error) {
	t.Helper()
	root := NewRoot()
	cmd, _, err := root.Find(path)
	if err != nil {
		t.Fatal(err)
	}
	var got *Config
	var loadErr error
	cmd.RunE = func(c *cobra.Command, _ []string) error {
		got, loadErr = load(c)
		return nil
	}
	root.SetArgs(append(path, args...))
	root.SetOut(&bytes.Buffer{})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	return got, loadErr
}

func TestUnitCommandFlagsAreSettingsOfTheirSection(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "lab.yaml")
	body := "tunnel:\n  session-directory: /file\n  binary: /bin/cloudflared\napp:\n  journal-directory: /journals\n" +
		"tls:\n  directory: /pki\npassword:\n  scheme: bcrypt\n"
	if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := commandSettings(t, []string{"tunnel", "url"}, "--config", file)
	if err != nil || c.Tunnel.SessionDirectory != "/file" || c.Tunnel.Binary != "/bin/cloudflared" || c.App.JournalDirectory != "/journals" ||
		c.TLS.Directory != "/pki" || c.Password.Scheme != "bcrypt" {
		t.Errorf("file = %+v, %v", c, err)
	}
	t.Setenv("INFRAWEAVE_LAB_TUNNEL_SESSION_DIRECTORY", "/environment")
	if c, err := commandSettings(t, []string{"tunnel", "url"}, "--config", file); err != nil || c.Tunnel.SessionDirectory != "/environment" {
		t.Errorf("environment over file = %+v, %v", c, err)
	}
	if c, err := commandSettings(t, []string{"tunnel", "url"}, "--config", file, "--session-directory", "/flag"); err != nil || c.Tunnel.SessionDirectory != "/flag" {
		t.Errorf("flag over environment = %+v, %v", c, err)
	}
	if c, err := commandSettings(t, []string{"password", "hash"}, "--scheme", "pbkdf2"); err != nil || c.Password.Scheme != "pbkdf2" {
		t.Errorf("password hash --scheme = %+v, %v", c, err)
	}
	for _, unknown := range []string{"tunnel:\n  url: x\n", "app:\n  private-key: x\n", "tls:\n  key: x\n", "password:\n  password: x\n"} {
		bad := filepath.Join(dir, "bad.yaml")
		if err := os.WriteFile(bad, []byte(unknown), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := commandSettings(t, []string{"tunnel", "stop"}, "--config", bad); err == nil {
			t.Errorf("%q loaded", unknown)
		}
	}
}

func TestUnitMapsOutputAndRecordFeaturesAreSettings(t *testing.T) {
	if c, err := commandSettings(t, []string{"maps", "features"}, "-o", "/maps/features.json", "a.json"); err != nil ||
		c.Maps.Output != "/maps/features.json" {
		t.Errorf("maps features -o = %+v, %v", c, err)
	}
	t.Setenv("INFRAWEAVE_LAB_MAPS_OUTPUT", "/environment.json")
	if c, err := commandSettings(t, []string{"maps", "features"}, "a.json"); err != nil || c.Maps.Output != "/environment.json" {
		t.Errorf("INFRAWEAVE_LAB_MAPS_OUTPUT = %+v, %v", c, err)
	}
	if c, err := commandSettings(
		t,
		[]string{"run"},
		"--record-features",
		"--hosting-environment",
		"local-machine",
		"--capability-profile",
		"product-feature-acceptance",
		"--parallel-job-partition",
		"identity",
	); err != nil || !c.Run.RecordFeatures || c.Run.HostingEnvironment != "local-machine" ||
		c.Run.CapabilityProfile != "product-feature-acceptance" || c.Run.ParallelJobPartition != "identity" {
		t.Errorf("run --record-features = %+v, %v", c, err)
	}
}

func TestUnitTunnelWaitIsASetting(t *testing.T) {
	if c, err := commandSettings(t, []string{"tunnel", "url"}); err != nil || c.Tunnel.Wait != tunnel.DefaultWait {
		t.Errorf("default = %+v, %v", c, err)
	}
	file := filepath.Join(t.TempDir(), "lab.yaml")
	if err := os.WriteFile(file, []byte("tunnel:\n  wait: 2m\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if c, err := commandSettings(t, []string{"tunnel", "url"}, "--config", file); err != nil || c.Tunnel.Wait != 2*time.Minute {
		t.Errorf("file = %+v, %v", c, err)
	}
	t.Setenv("INFRAWEAVE_LAB_TUNNEL_WAIT", "30s")
	if c, err := commandSettings(t, []string{"tunnel", "url"}, "--config", file); err != nil || c.Tunnel.Wait != 30*time.Second {
		t.Errorf("environment over file = %+v, %v", c, err)
	}
	if c, err := commandSettings(t, []string{"tunnel", "url"}, "--config", file, "--wait", "0"); err != nil || c.Tunnel.Wait != 0 {
		t.Errorf("flag over environment = %+v, %v", c, err)
	}
}

func TestUnitTLSIssueRunsFromTheRoot(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "pki")
	if out, errOut, code := run(t, "tls", "issue", "--directory", dir); code != 0 || out != "" {
		t.Fatalf("tls issue = %d %q %q", code, out, errOut)
	}
	for _, name := range []string{pki.CA, pki.Certificate, pki.Key} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Error(err)
		}
	}
}

func TestUnitPasswordHashReadsStandardInput(t *testing.T) {
	root := NewRoot()
	var out bytes.Buffer
	root.SetIn(strings.NewReader("correct horse\n"))
	root.SetOut(&out)
	root.SetArgs([]string{"password", "hash", "--scheme", "pbkdf2"})
	if err := root.Execute(); err != nil || !strings.HasPrefix(out.String(), "$pbkdf2-sha256$") || strings.Contains(out.String(), "correct horse") {
		t.Errorf("password hash = %q, %v", out.String(), err)
	}
}

func TestUnitAppAndTunnelFailuresNameTheirCause(t *testing.T) {
	t.Setenv("LAB_GITHUB_APP_ID", "")
	if _, errOut, code := run(t, "app", "check"); code != 1 || !strings.Contains(errOut, "LAB_GITHUB_APP_ID is not set") {
		t.Errorf("app check without an App = %d %s", code, errOut)
	}
	if _, errOut, code := run(t, "tunnel", "url"); code != 1 || !strings.Contains(errOut, "--session-directory is required") {
		t.Errorf("tunnel url without a session = %d %s", code, errOut)
	}
}
