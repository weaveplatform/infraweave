package terraform_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const owner = "iw-lab-owned"

// stage is a stage in a new directory clouds/aws/cluster, run by f.
func stage(t *testing.T, f *fake) (*terraform.Stage, *bytes.Buffer) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "clouds", "aws", "cluster")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var printed bytes.Buffer
	r := &evidence.Redactor{}
	r.Identifiers(map[string]string{"account_id": "123456789012"})
	r.Secret("s3cr3t-password", "[redacted secret]")
	return &terraform.Stage{
		Directory: dir, Root: "/roots/cluster", Terraform: "terraform", Runner: f,
		Progress: evidence.NewProgress(&printed, r), Redactor: r,
		Env: []string{"PATH=/bin", "TF_LOG=TRACE", "TF_LOG_PATH=/tmp/tf.log", "TF_DATA_DIR=/elsewhere"},
	}, &printed
}

// planning answers plan by writing the saved plan, output with value, and
// every other command with nothing.
func planning(value string) func([]string, io.Writer, io.Writer) int {
	return func(args []string, stdout, _ io.Writer) int {
		switch args[1] {
		case "plan":
			if err := os.WriteFile(flag(args, "out"), []byte("saved plan"), 0o600); err != nil {
				return 9
			}
		case "output":
			_, _ = io.WriteString(stdout, value+"\n")
		}
		return 0
	}
}

// The synctest clock stands still while the commands run, so the time the
// stage prints does not depend on how fast the machine is.
func TestUnitUpInitializesPlansAppliesThatPlanAndReadsTheOutput(t *testing.T) {
	synctest.Test(t, upInitializesPlansAppliesAndReads)
}

func upInitializesPlansAppliesAndReads(t *testing.T) {
	t.Helper()
	f := &fake{answer: planning(`{"id":"cluster"}`)}
	s, printed := stage(t, f)
	var journal []string
	out, err := s.Up(t.Context(), terraform.Up{
		Variables: map[string]string{"owner": owner}, Bound: 25 * time.Minute, Output: "cluster",
		Applying: func() error { journal = append(journal, "applying"); return nil },
		Applied:  func() error { journal = append(journal, "applied"); return nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != `{"id":"cluster"}` {
		t.Errorf("output = %s", out)
	}
	dir := s.Directory
	want := [][]string{
		{
			"-chdir=/roots/cluster", "init", "-input=false", "-no-color", "-lockfile=readonly",
			"-backend-config=path=" + filepath.Join(dir, "terraform.tfstate"),
		},
		{
			"-chdir=/roots/cluster", "plan", "-input=false", "-no-color", "-var-file=" + filepath.Join(dir, "variables.tfvars.json"),
			"-out=" + filepath.Join(dir, "deployment.tfplan"),
		},
		{"-chdir=/roots/cluster", "apply", "-input=false", "-no-color", filepath.Join(dir, "deployment.tfplan")},
		{"-chdir=/roots/cluster", "output", "-no-color", "-json", "cluster"},
	}
	got := make([][]string, len(f.calls))
	for i, c := range f.calls {
		got[i] = c.args
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("commands (-want +got):\n%s", diff)
	}
	env := []string{"PATH=/bin", "TF_IN_AUTOMATION=1", "TF_INPUT=0", "TF_DATA_DIR=" + filepath.Join(dir, "terraform-data")}
	if diff := cmp.Diff(env, f.calls[0].env); diff != "" {
		t.Errorf("environment (-want +got):\n%s", diff)
	}
	if diff := cmp.Diff([]string{"applying", "applied"}, journal); diff != "" {
		t.Errorf("journal (-want +got):\n%s", diff)
	}
	info, err := os.Stat(filepath.Join(dir, "variables.tfvars.json"))
	if err != nil || info.Mode().Perm() != 0o600 && os.PathSeparator == '/' {
		t.Errorf("variables file = %v, %v", info, err)
	}
	for _, line := range []string{"aws      cluster: init and plan", "aws      cluster: apply (bound 25m00s)", "aws      cluster: applied in 0s"} {
		if !strings.Contains(printed.String(), line) {
			t.Errorf("printed %q, want %q", printed.String(), line)
		}
	}
}

func TestUnitUpStopsAtTheFirstFailingStep(t *testing.T) {
	refused := errors.New("journal unwritable")
	for _, tc := range []struct {
		name     string
		failVerb string
		up       terraform.Up
		want     []string
	}{
		{name: "init", failVerb: "init", want: []string{"init"}},
		{name: "plan", failVerb: "plan", want: []string{"init", "plan"}},
		{name: "applying", up: terraform.Up{Applying: func() error { return refused }}, want: []string{"init", "plan"}},
		{name: "apply", failVerb: "apply", want: []string{"init", "plan", "apply"}},
		{name: "applied", up: terraform.Up{Applied: func() error { return refused }}, want: []string{"init", "plan", "apply"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			answer := planning("{}")
			f := &fake{answer: func(args []string, stdout, stderr io.Writer) int {
				if args[1] == tc.failVerb {
					return 1
				}
				return answer(args, stdout, stderr)
			}}
			s, _ := stage(t, f)
			if _, err := s.Up(t.Context(), tc.up); err == nil {
				t.Fatal("Up passed")
			}
			if diff := cmp.Diff(tc.want, f.verbs()); diff != "" {
				t.Errorf("commands (-want +got):\n%s", diff)
			}
		})
	}
}

func TestUnitInitTakesARemoteBackendsConfiguration(t *testing.T) {
	f := &fake{}
	s, _ := stage(t, f)
	s.Backend = []string{"bucket=iw-lab-state", "key=landing-zone/aws.tfstate", "/private/backend.hcl"}
	if err := s.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"-chdir=/roots/cluster", "init", "-input=false", "-no-color", "-lockfile=readonly",
		"-backend-config=bucket=iw-lab-state", "-backend-config=key=landing-zone/aws.tfstate", "-backend-config=/private/backend.hcl",
	}
	if diff := cmp.Diff(want, f.calls[0].args); diff != "" {
		t.Errorf("init (-want +got):\n%s", diff)
	}
}

func TestUnitApplyRefusesAPlanItDidNotWrite(t *testing.T) {
	f := &fake{answer: planning("{}")}
	s, _ := stage(t, f)
	if err := s.Apply(t.Context(), time.Minute); !errors.Is(err, terraform.ErrPlan) ||
		!strings.Contains(err.Error(), "aws cluster has no saved plan to apply") {
		t.Errorf("Apply without a plan = %v", err)
	}
	if err := s.Plan(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(f.calls[0].args, func(a string) bool { return strings.HasPrefix(a, "-var-file=") }) {
		t.Errorf("a plan without variables names a variables file: %v", f.calls[0].args)
	}
	if err := os.WriteFile(filepath.Join(s.Directory, "deployment.tfplan"), []byte("another plan"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Apply(t.Context(), time.Minute); !errors.Is(err, terraform.ErrPlan) ||
		!strings.Contains(err.Error(), "changed since it was written; refusing apply") {
		t.Errorf("Apply of a changed plan = %v", err)
	}
	if slices.Contains(f.verbs(), "apply") {
		t.Error("a plan Plan did not write was applied")
	}

	missing := &fake{}
	s, _ = stage(t, missing)
	if err := s.Plan(t.Context(), nil); !errors.Is(err, terraform.ErrPlan) {
		t.Errorf("Plan that wrote no plan = %v", err)
	}
	s.Directory = filepath.Join(s.Directory, "missing")
	if err := s.Plan(t.Context(), map[string]string{}); err == nil || !strings.Contains(err.Error(), "terraform variables") {
		t.Errorf("Plan into a missing directory = %v", err)
	}
}

// failedApply is the log of an apply whose provisioner failed, with a
// secret and an account identifier in its output.
const failedApply = `terraform_data.cluster: Creating...
terraform_data.cluster: Creation complete after 0s [id=123456789012]
terraform_data.failure[0]: Creating...
terraform_data.failure[0]: Provisioning with 'local-exec'...

Error: local-exec provisioner error

  with terraform_data.failure[0],
  on main.tf line 18, in resource "terraform_data" "failure":
  18:   provisioner "local-exec" {

Error running command 'exit 1' with password s3cr3t-password: exit status 1.
`

func TestUnitAFailedApplyCarriesTerraformsErrorAndTheRedactedExcerpt(t *testing.T) {
	f := &fake{answer: func(args []string, stdout, stderr io.Writer) int {
		if args[1] == "apply" {
			_, _ = io.WriteString(stderr, failedApply)
			return 1
		}
		return planning("{}")(args, stdout, stderr)
	}}
	s, printed := stage(t, f)
	if err := os.WriteFile(filepath.Join(s.Directory, "terraform.log"), []byte("Error: an earlier command's\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Plan(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	err := s.Apply(t.Context(), time.Minute)
	var failure *terraform.Failure
	if !errors.As(err, &failure) || !errors.Is(err, terraform.ErrFailed) {
		t.Fatalf("Apply = %v, want a Failure", err)
	}
	want := "Terraform apply failed in aws cluster: local-exec provisioner error " +
		"(Error running command 'exit 1' with password [redacted secret]: exit status 1.); its log is in the evidence"
	if err.Error() != want {
		t.Errorf("error = %q\nwant    %q", err.Error(), want)
	}
	excerpt := strings.Join(failure.Excerpt, "\n")
	for _, kept := range []string{"terraform_data.cluster: Creating...", "Error: local-exec provisioner error", "[id=[account_id]]"} {
		if !strings.Contains(excerpt, kept) {
			t.Errorf("excerpt lacks %q:\n%s", kept, excerpt)
		}
	}
	for _, leaked := range []string{"s3cr3t-password", "123456789012", "an earlier command's"} {
		if strings.Contains(excerpt, leaked) || strings.Contains(printed.String(), leaked) {
			t.Errorf("%q reached the excerpt or the progress lines", leaked)
		}
	}
	for _, line := range []string{
		"aws      cluster apply failed after 0s: local-exec provisioner error",
		"::group::aws cluster apply: Terraform log excerpt", "::endgroup::",
	} {
		if !strings.Contains(printed.String(), line) {
			t.Errorf("printed %q, want %q", printed.String(), line)
		}
	}
}

func TestUnitAStageWithoutProgressStillFails(t *testing.T) {
	f := &fake{answer: func(_ []string, _, stderr io.Writer) int {
		_, _ = io.WriteString(stderr, "no error line\n")
		return 2
	}}
	s, _ := stage(t, f)
	s.Progress, s.Name, s.Where = nil, "dns", "bootstrap"
	err := s.Init(t.Context())
	var failure *terraform.Failure
	if !errors.As(err, &failure) || err.Error() != "Terraform init failed in bootstrap dns; its log is in the evidence" ||
		!slices.Equal(failure.Excerpt, []string{"no error line"}) {
		t.Errorf("Init = %v, %#v", err, failure)
	}
}

func TestUnitACommandPastItsBoundNamesTheStageAndTheBound(t *testing.T) {
	f := &fake{answer: func([]string, io.Writer, io.Writer) int { return -1 }}
	s, _ := stage(t, f)
	s.Timeout = 50 * time.Millisecond
	_, err := s.Output(t.Context(), "cluster")
	if !errors.Is(err, command.ErrBound) || !strings.Contains(err.Error(), "cluster output timed out after 0.05 seconds") {
		t.Errorf("Output past its bound = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = s.StateList(ctx)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "terraform state in aws cluster") {
		t.Errorf("StateList after cancellation = %v", err)
	}
	s.Directory = filepath.Join(s.Directory, "missing")
	if err := s.Init(t.Context()); err == nil || !strings.Contains(err.Error(), "terraform log") {
		t.Errorf("Init without its directory = %v", err)
	}
}

func TestUnitOutputsReadsEveryOutputValueAndKeepsThemOutOfTheLog(t *testing.T) {
	const value = "outputs-only-value-42"
	f := &fake{answer: planning(`{"bucket":{"sensitive":true,"type":"string","value":"` + value + `"},"roles":{"sensitive":false,"value":{"writer":"w"}}}`)}
	s, _ := stage(t, f)
	got, err := s.Outputs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if string(got["bucket"]) != `"`+value+`"` || string(got["roles"]) != `{"writer":"w"}` || len(got) != 2 {
		t.Errorf("outputs = %s", got)
	}
	if want := []string{"-chdir=/roots/cluster", "output", "-no-color", "-json"}; !slices.Equal(f.calls[0].args, want) {
		t.Errorf("args = %v, want %v", f.calls[0].args, want)
	}
	if log, err := repofiles.Read(t, filepath.Join(s.Directory, terraform.LogFile)); err != nil || strings.Contains(string(log), value) {
		t.Errorf("log = %q, %v; want no output value", log, err)
	}
	f.answer = planning("not json")
	if _, err := s.Outputs(t.Context()); !errors.Is(err, terraform.ErrNotJSON) {
		t.Errorf("outputs of non-JSON = %v, want ErrNotJSON", err)
	}
	f.answer = func([]string, io.Writer, io.Writer) int { return 1 }
	if _, err := s.Outputs(t.Context()); !errors.Is(err, terraform.ErrFailed) {
		t.Errorf("failed outputs = %v, want ErrFailed", err)
	}
}

func TestUnitOutputsWithoutSensitiveHideEachSensitiveValue(t *testing.T) {
	const value = "unknown-secret-value-77"
	f := &fake{answer: planning(`{"bucket":{"sensitive":true,"value":"` + value + `"},"roles":{"sensitive":false,"value":{"writer":"w"}}}`)}
	s, _ := stage(t, f)
	got, err := s.OutputsWithoutSensitive(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if string(got["bucket"]) != `"`+terraform.SensitiveMarker+`"` || string(got["roles"]) != `{"writer":"w"}` || len(got) != 2 {
		t.Errorf("outputs = %s", got)
	}
	f.answer = planning("not json")
	if _, err := s.OutputsWithoutSensitive(t.Context()); !errors.Is(err, terraform.ErrNotJSON) {
		t.Errorf("outputs of non-JSON = %v", err)
	}
}

func TestUnitInitRefusesARootWhoseStateTerraformWouldKeepElsewhere(t *testing.T) {
	for _, tc := range []struct{ name, recorded, want string }{
		{name: "no backend block", recorded: "none", want: `the root declares no backend block of type "local"`},
		{name: "another path", recorded: `{"backend":{"type":"local","config":{"path":"/roots/cluster/terraform.tfstate"}}}`, want: "would not keep its state in"},
		{name: "another backend", recorded: `{"backend":{"type":"s3","config":{}}}`, want: "would not keep its state in"},
		{name: "unreadable record", recorded: "not json", want: "read the backend init recorded"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := stage(t, &fake{recorded: tc.recorded})
			err := s.Init(t.Context())
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.HasPrefix(err.Error(), "aws cluster: ") {
				t.Errorf("Init = %v, want %q", err, tc.want)
			}
			if tc.recorded != "not json" && !errors.Is(err, terraform.ErrBackend) {
				t.Errorf("Init = %v, want ErrBackend", err)
			}
		})
	}
	s, _ := stage(t, &fake{recorded: "none"})
	if err := os.MkdirAll(filepath.Join(s.Directory, terraform.DataDirectory, terraform.BackendFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.Init(t.Context()); err == nil || !strings.Contains(err.Error(), "read the backend init recorded") {
		t.Errorf("Init with an unreadable record = %v", err)
	}
}

func TestUnitInitRefusesARemoteRootOfAnotherBackendType(t *testing.T) {
	for _, tc := range []struct{ name, backendType, recorded, want string }{
		{name: "the declared type", backendType: "s3", recorded: `{"backend":{"type":"s3","config":{}}}`},
		{name: "the local backend", backendType: "s3", recorded: `{"backend":{"type":"local","config":{}}}`, want: `the root declares no backend block of type "s3"`},
		{name: "no backend block", backendType: "s3", recorded: "none", want: `the root declares no backend block of type "s3"`},
		{name: "no type to check", recorded: "none"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := stage(t, &fake{recorded: tc.recorded})
			s.Backend, s.BackendType = []string{"key=runs/owner/aws/cluster/terraform.tfstate"}, tc.backendType
			err := s.Init(t.Context())
			if tc.want == "" {
				if err != nil {
					t.Errorf("Init = %v", err)
				}
				return
			}
			if !errors.Is(err, terraform.ErrBackend) || !strings.Contains(err.Error(), tc.want) || !strings.HasPrefix(err.Error(), "aws cluster: ") {
				t.Errorf("Init = %v, want ErrBackend naming %q", err, tc.want)
			}
		})
	}
}
