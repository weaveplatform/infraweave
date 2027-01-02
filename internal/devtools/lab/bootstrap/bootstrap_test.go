package bootstrap_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/bootstrap"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// everything is what bootstrap printed, logged, recorded and passed as
// arguments.
func (h *harness) everything(t *testing.T) string {
	t.Helper()
	text := h.stdout.String() + h.stderr.String() + h.runner.argv()
	for _, f := range []string{terraform.LogFile, bootstrap.RecordFile} {
		raw, err := repofiles.Read(t, filepath.Join(h.directory, f))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		text += string(raw)
	}
	return text
}

func (h *harness) record(t *testing.T) bootstrap.Record {
	t.Helper()
	raw, err := repofiles.Read(t, filepath.Join(h.directory, bootstrap.RecordFile))
	if err != nil {
		t.Fatal(err)
	}
	var r bootstrap.Record
	if err := json.Unmarshal(raw, &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestUnitBootstrapAppliesAfterTheTypedNameAndWritesTheMappedSecrets(t *testing.T) {
	h := newHarness(t)
	if err := h.run(t, fixtureRoot+"\n", fixtureRoot); err != nil {
		t.Fatalf("bootstrap: %v\n%s", err, h.stderr.String())
	}
	want := []string{"gh auth token", "init", "output", "plan", "show", "apply", "output"}
	if diff := cmp.Diff(want, h.runner.verbs()); diff != "" {
		t.Errorf("commands (-want +got):\n%s", diff)
	}
	if got := h.github.secret(fixtureEnv, "FIXTURE_BUCKET"); got != bucketValue {
		t.Errorf("FIXTURE_BUCKET = %q", got)
	}
	if got := h.github.secret(fixtureEnv, "FIXTURE_WRITER_ROLE"); got != writerValue {
		t.Errorf("FIXTURE_WRITER_ROLE = %q", got)
	}
	if !strings.Contains(h.stderr.String(), "Type fixture/aws to apply this plan: ") {
		t.Errorf("no prompt in %q", h.stderr.String())
	}
	for _, line := range []string{
		"Plan: 1 to add, 0 to change, 0 to destroy.", "terraform_data.bucket: create",
		"Wrote 2 secrets to fixture-cloud: FIXTURE_BUCKET, FIXTURE_WRITER_ROLE",
	} {
		if !strings.Contains(h.stdout.String(), line) {
			t.Errorf("stdout lacks %q:\n%s", line, h.stdout.String())
		}
	}
	if found := leaks(h.everything(t)); len(found) > 0 {
		t.Errorf("output, log, record or argv carry %q", found)
	}
	log, err := repofiles.Read(t, filepath.Join(h.directory, terraform.LogFile))
	if err != nil || !strings.Contains(string(log), `bucket = "[redacted FIXTURE_BUCKET]"`) {
		t.Errorf("log = %q, %v; want the applied output redacted", log, err)
	}
	if _, err := os.Stat(filepath.Join(h.directory, terraform.PlanFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("saved plan remains: %v", err)
	}
	// Windows reports no owner-only mode.
	if info, err := os.Stat(h.directory); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o700) {
		t.Errorf("directory mode = %v, %v", info, err)
	}
	r := h.record(t)
	if !r.Applied || r.Environment != fixtureEnv || !slices.Equal(r.Secrets, []string{"FIXTURE_BUCKET", "FIXTURE_WRITER_ROLE"}) ||
		r.Plan.Add != 1 || r.Error != "" {
		t.Errorf("record = %+v", r)
	}
}

func TestUnitBootstrapOfAnAppliedRootWritesTheSameSecretsWithoutAPrompt(t *testing.T) {
	h := newHarness(t)
	h.runner.outputs, h.runner.changes = h.runner.applied, nil
	if err := h.run(t, "", fixtureRoot); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	if slices.Contains(h.runner.verbs(), "apply") || strings.Contains(h.stderr.String(), "Type ") {
		t.Errorf("an empty plan applied or prompted: %v %q", h.runner.verbs(), h.stderr.String())
	}
	if !strings.Contains(h.stdout.String(), "No changes; nothing to apply.") ||
		h.github.secret(fixtureEnv, "FIXTURE_WRITER_ROLE") != writerValue {
		t.Errorf("stdout = %q", h.stdout.String())
	}
	if r := h.record(t); r.Applied || len(r.Secrets) != 2 {
		t.Errorf("record = %+v", r)
	}
	if found := leaks(h.everything(t)); len(found) > 0 {
		t.Errorf("output, log, record or argv carry %q", found)
	}
}

func TestUnitBootstrapRefusesToApplyWithoutTheTypedName(t *testing.T) {
	for name, stdin := range map[string]string{
		"another name":    "fixture\n",
		"end of input":    "",
		"name without nl": fixtureRoot,
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			err := h.run(t, stdin, fixtureRoot)
			if !errors.Is(err, bootstrap.ErrNotConfirmed) {
				t.Fatalf("bootstrap = %v, want ErrNotConfirmed", err)
			}
			if slices.Contains(h.runner.verbs(), "apply") || h.github.secret(fixtureEnv, "FIXTURE_BUCKET") != "" {
				t.Errorf("applied or wrote a secret: %v", h.runner.verbs())
			}
			if _, err := os.Stat(filepath.Join(h.directory, terraform.PlanFile)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("saved plan remains: %v", err)
			}
			if r := h.record(t); r.Applied || !strings.Contains(r.Error, "not confirmed") {
				t.Errorf("record = %+v", r)
			}
		})
	}
}

func TestUnitBootstrapRefusesInCI(t *testing.T) {
	for _, variable := range []string{"CI", "GITHUB_ACTIONS"} {
		h := newHarness(t)
		h.env[variable] = "true"
		if err := h.run(t, fixtureRoot+"\n", fixtureRoot); !errors.Is(err, bootstrap.ErrCI) {
			t.Errorf("%s: bootstrap = %v, want ErrCI", variable, err)
		}
		if len(h.runner.verbs()) != 0 {
			t.Errorf("%s: ran %v", variable, h.runner.verbs())
		}
	}
}

func TestUnitPreflightNamesTheCheckThatFails(t *testing.T) {
	for _, tc := range []struct {
		check string
		set   func(*testing.T, *harness)
	}{
		{"inputs: inputs: terraform.tfvars sets no role", func(t *testing.T, h *harness) {
			writeTFVars(t, h, "bucket = \"b\"\n")
		}},
		{"inputs: inputs: terraform.tfvars", func(t *testing.T, h *harness) {
			if err := os.Remove(filepath.Join(h.repository, bootstrap.RootsDirectory, fixtureRoot, bootstrap.VariablesFile)); err != nil {
				t.Fatal(err)
			}
		}},
		{
			"operator identity: the backend profile is not the operator: profile infraweave-lab signs in as role/Administrator, not user/infraweave-lab-operator",
			func(_ *testing.T, h *harness) { h.aws.arn = "arn:aws:iam::" + accountID + ":role/Administrator" },
		},
		{"state bucket: head bucket iw-lab-fixture-state", func(_ *testing.T, h *harness) { h.aws.bucket = http.StatusForbidden }},
		{
			"prerequisite base/aws: no state at base/aws/terraform.tfstate; bootstrap base/aws first",
			func(_ *testing.T, h *harness) { h.aws.objects = map[string]bool{} },
		},
		{
			"GitHub environment fixture-cloud: the repository has no such environment: fixture-cloud",
			func(_ *testing.T, h *harness) { delete(h.github.environments, fixtureEnv) },
		},
		{
			"GitHub environment fixture-cloud: GitHub: read environment fixture-cloud: HTTP 403",
			func(_ *testing.T, h *harness) { h.github.envStatus = http.StatusForbidden },
		},
		{"GitHub sign-in: GitHub: ", func(_ *testing.T, h *harness) { h.runner.ghFails = true }},
		{"GitHub sign-in: GitHub: gh auth token printed no token", func(_ *testing.T, h *harness) { h.runner.ghToken = "" }},
	} {
		t.Run(tc.check, func(t *testing.T) {
			h := newHarness(t)
			tc.set(t, h)
			err := h.run(t, fixtureRoot+"\n", fixtureRoot)
			if !errors.Is(err, bootstrap.ErrPreflight) || !strings.Contains(err.Error(), "preflight: "+tc.check) {
				t.Fatalf("bootstrap = %v, want preflight: %s", err, tc.check)
			}
			for _, v := range h.runner.verbs() {
				if !strings.HasPrefix(v, "gh ") {
					t.Errorf("ran terraform %s after a failed preflight", v)
				}
			}
			if found := leaks(err.Error()); len(found) > 0 {
				t.Errorf("error carries %q", found)
			}
		})
	}
}

func writeTFVars(t *testing.T, h *harness, body string) {
	t.Helper()
	path := filepath.Join(h.repository, bootstrap.RootsDirectory, fixtureRoot, bootstrap.VariablesFile)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUnitPreflightRefusesAProfileThatDoesNotLoad(t *testing.T) {
	h := newHarness(t)
	h.tools.AWS = func(ctx context.Context, s bootstrap.State) (bootstrap.Backend, error) {
		return bootstrap.NewAWS(ctx, s, bootstrap.AWSOptions{
			ConfigFiles:      []string{filepath.Join(t.TempDir(), "none")},
			CredentialsFiles: []string{filepath.Join(t.TempDir(), "none")},
		})
	}
	err := h.run(t, "", fixtureRoot)
	if !errors.Is(err, bootstrap.ErrPreflight) || !strings.Contains(err.Error(), "operator identity: AWS profile infraweave-lab") {
		t.Errorf("bootstrap = %v", err)
	}
}

func TestUnitARootWithoutSecretsAppliesWithoutGitHub(t *testing.T) {
	h := newHarness(t)
	h.runner.applied = map[string]any{"id": "base-0123456789"}
	if err := h.run(t, "base/aws\n", "base/aws"); err != nil {
		t.Fatalf("bootstrap: %v", err)
	}
	if want := []string{"init", "output", "plan", "show", "apply", "output"}; !slices.Equal(h.runner.verbs(), want) {
		t.Errorf("commands = %v, want %v", h.runner.verbs(), want)
	}
	if strings.Contains(h.stdout.String(), "Wrote") || strings.Contains(h.everything(t), "base-0123456789") {
		t.Errorf("stdout = %q; or an output value was printed", h.stdout.String())
	}
}

func TestUnitAMappedOutputThatIsMissingWritesNoSecret(t *testing.T) {
	for name, applied := range map[string]map[string]any{
		"no output":     {"bucket": bucketValue},
		"not an object": {"bucket": bucketValue, "roles": "flat"},
		"no key":        {"bucket": bucketValue, "roles": map[string]any{"deleter": "d"}},
		"not a string":  {"bucket": bucketValue, "roles": map[string]any{"writer": 7}},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.runner.applied = applied
			err := h.run(t, fixtureRoot+"\n", fixtureRoot)
			if !errors.Is(err, bootstrap.ErrOutput) || !strings.Contains(err.Error(), "FIXTURE_WRITER_ROLE: output roles") {
				t.Fatalf("bootstrap = %v, want ErrOutput naming roles", err)
			}
			if h.github.secret(fixtureEnv, "FIXTURE_BUCKET") != "" {
				t.Error("a secret was written before every value resolved")
			}
		})
	}
}

func TestUnitAFailedWriteOrTerraformCommandEndsTheBootstrap(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(*harness)
		want error
	}{
		{"put", func(h *harness) { h.github.putStatus = http.StatusForbidden }, bootstrap.ErrGitHub},
		{"public key", func(h *harness) { h.github.publicKey = "not a key" }, bootstrap.ErrGitHub},
		{"init", func(h *harness) { h.runner.fail = "init" }, terraform.ErrFailed},
		{"plan", func(h *harness) { h.runner.fail = "plan" }, terraform.ErrFailed},
		{"show", func(h *harness) { h.runner.fail = "show" }, terraform.ErrFailed},
		{"apply", func(h *harness) { h.runner.fail = "apply" }, terraform.ErrFailed},
		{"output", func(h *harness) { h.runner.fail = "output" }, terraform.ErrFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			tc.set(h)
			err := h.run(t, fixtureRoot+"\n", fixtureRoot)
			if !errors.Is(err, tc.want) {
				t.Fatalf("bootstrap = %v, want %v", err, tc.want)
			}
			if r := h.record(t); r.Error == "" || len(r.Secrets) != 0 {
				t.Errorf("record = %+v", r)
			}
			if found := leaks(h.everything(t) + err.Error()); len(found) > 0 {
				t.Errorf("output, log, record, argv or error carry %q", found)
			}
		})
	}
}

func TestUnitOutputsAlreadyInStateAreRedactedBeforeThePlanPrints(t *testing.T) {
	h := newHarness(t)
	h.runner.outputs = map[string]any{"bucket": bucketValue}
	h.runner.applied = map[string]any{"bucket": bucketValue, "roles": map[string]any{"writer": writerValue}}
	if err := h.run(t, fixtureRoot+"\n", fixtureRoot); err != nil {
		t.Fatal(err)
	}
	if found := leaks(h.everything(t)); len(found) > 0 {
		t.Errorf("carry %q", found)
	}
}

func TestUnitBootstrapRefusesAnUnknownRootAndAMissingArgument(t *testing.T) {
	h := newHarness(t)
	if err := h.run(t, "", "nothing/aws"); !errors.Is(err, bootstrap.ErrMapping) || !strings.Contains(err.Error(), "base/aws, fixture/aws") {
		t.Errorf("unknown root = %v", err)
	}
	if err := h.run(t, ""); err == nil {
		t.Error("no root was accepted")
	}
	if err := h.run(t, "", "--check", "a/aws", "b/aws"); err == nil {
		t.Error("check of two roots was accepted")
	}
	h.tools.Repository = func() (string, error) { return "", errors.New("no repository here") }
	if err := h.run(t, "", fixtureRoot); err == nil || !strings.Contains(err.Error(), "no repository here") {
		t.Errorf("without a repository = %v", err)
	}
	h.tools.Repository = func() (string, error) { return t.TempDir(), nil }
	if err := h.run(t, "", fixtureRoot); !errors.Is(err, bootstrap.ErrMapping) {
		t.Errorf("without a mapping = %v", err)
	}
}

func TestUnitBootstrapDefaultsToANewPrivateTemporaryDirectory(t *testing.T) {
	h := newHarness(t)
	temp := t.TempDir()
	for _, v := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(v, temp)
	}
	cmd := bootstrap.NewCommand(func(*cobra.Command) (bootstrap.Settings, error) { return bootstrap.Settings{}, nil }, h.tools)
	cmd.SetArgs([]string{"base/aws"})
	cmd.SetIn(strings.NewReader("base/aws\n"))
	cmd.SetOut(&h.stdout)
	cmd.SetErr(&h.stderr)
	if err := cmd.ExecuteContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	line, _, _ := strings.Cut(h.stderr.String(), "\n")
	dir, ok := strings.CutPrefix(line, "bootstrap base/aws in ")
	if !ok || !strings.HasPrefix(dir, os.TempDir()) {
		t.Fatalf("first line = %q", line)
	}
	if info, err := os.Stat(filepath.Join(dir, bootstrap.RecordFile)); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Errorf("record = %v, %v", info, err)
	}
}

func TestUnitBootstrapRefusesADirectoryItCannotCreate(t *testing.T) {
	h := newHarness(t)
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	h.directory = filepath.Join(file, "below")
	if err := h.run(t, "", "base/aws"); err == nil || !strings.Contains(err.Error(), "directory") {
		t.Errorf("bootstrap = %v", err)
	}
}

func TestUnitTheSettingsLoaderFailureEndsTheCommand(t *testing.T) {
	h := newHarness(t)
	cmd := bootstrap.NewCommand(func(*cobra.Command) (bootstrap.Settings, error) {
		return bootstrap.Settings{}, errors.New("settings do not load")
	}, h.tools)
	cmd.SetArgs([]string{"base/aws"})
	cmd.SetOut(&h.stdout)
	cmd.SetErr(&h.stderr)
	if err := cmd.ExecuteContext(t.Context()); err == nil || err.Error() != "settings do not load" {
		t.Errorf("execute = %v", err)
	}
}

// The backend blocks name no bucket, so init names it: the mapping's by
// default, and the configured one in its place, which preflight checks too.
func TestUnitBootstrapInitializesTheBackendWithTheStateBucket(t *testing.T) {
	for bucket, settings := range map[string]bootstrap.Settings{
		stateBucket:       {},
		secondStateBucket: {StateBucket: secondStateBucket},
	} {
		h := newHarness(t)
		h.aws.name, h.settings = bucket, settings
		h.runner.applied = map[string]any{"id": "base-0123456789"}
		if err := h.run(t, "base/aws\n", "base/aws"); err != nil {
			t.Fatalf("bootstrap with bucket %s: %v", bucket, err)
		}
		var initArgs []string
		for _, c := range h.runner.calls {
			if c.path == terraformBin && c.args[1] == "init" {
				initArgs = c.args
			}
		}
		if !slices.Contains(initArgs, "-backend-config=bucket="+bucket) {
			t.Errorf("init = %v, want -backend-config=bucket=%s", initArgs, bucket)
		}
	}
}
