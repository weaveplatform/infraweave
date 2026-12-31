package terraform_test

import (
	"encoding/json"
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
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
)

// resource is a managed resource of terraform show -json's root module.
func resource(kind string, values map[string]any) map[string]any {
	return map[string]any{"mode": "managed", "type": kind, "values": values}
}

// shown is terraform show -json of a state holding resources, and
// children as child modules.
func shown(resources []map[string]any, children ...map[string]any) string {
	root := map[string]any{"resources": resources}
	if len(children) > 0 {
		root["child_modules"] = children
	}
	raw, _ := json.Marshal(map[string]any{"values": map[string]any{"root_module": root}})
	return string(raw)
}

func dockerLabels(owner string) []any {
	labels := []any{map[string]any{"label": "io.infraweave.lab.capability-profile", "value": "policies"}}
	if owner != "" {
		labels = append(labels, map[string]any{"label": "io.infraweave.lab.owner", "value": owner})
	}
	return labels
}

// destroying answers state list with listed, then after a destroy with
// remaining, and show with state.
func destroying(state string, listed, remaining []string) func([]string, io.Writer, io.Writer) int {
	destroyed := false
	return func(args []string, stdout, _ io.Writer) int {
		switch args[1] {
		case "state":
			if destroyed {
				_, _ = io.WriteString(stdout, strings.Join(remaining, "\n"))
			} else {
				_, _ = io.WriteString(stdout, strings.Join(listed, "\n")+"\n")
			}
		case "show":
			_, _ = io.WriteString(stdout, state)
		case "destroy":
			destroyed = true
		}
		return 0
	}
}

// applied makes s look applied: a local state file and its variables.
func applied(t *testing.T, s *terraform.Stage, variables string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(s.Directory, "terraform.tfstate"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if variables == "" {
		return
	}
	if err := os.WriteFile(filepath.Join(s.Directory, "variables.tfvars.json"), []byte(variables), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUnitDestroyRefusesAStateAnotherOwnerApplied(t *testing.T) {
	ownership := `{"ownership":{"owner":"` + owner + `"}}`
	for _, tc := range []struct {
		name, state, variables string
	}{
		{
			name:      "a Docker container labelled by another owner",
			state:     shown([]map[string]any{resource("docker_container", map[string]any{"labels": dockerLabels("iw-lab-foreign")})}),
			variables: `{"owner":"` + owner + `"}`,
		},
		{
			name:      "a Docker network without the owner label",
			state:     shown([]map[string]any{resource("docker_network", map[string]any{"labels": dockerLabels("")})}),
			variables: `{"owner":"` + owner + `"}`,
		},
		{
			name: "a tag in a child module",
			state: shown(nil, map[string]any{"resources": []any{
				resource("aws_eks_cluster", map[string]any{"tags": map[string]any{"io.infraweave.lab.owner": "iw-lab-foreign"}}),
			}}),
			variables: ownership,
		},
		{
			name:      "a GCP label",
			state:     shown([]map[string]any{resource("google_container_cluster", map[string]any{"resource_labels": map[string]any{"io_infraweave_lab_owner": "iw-lab-foreign"}})}),
			variables: ownership,
		},
		{
			name:      "the variables of another owner",
			state:     shown(nil),
			variables: `{"ownership":{"owner":"iw-lab-foreign"}}`,
		},
		{
			name:      "variables that name no owner",
			state:     shown(nil),
			variables: `{"cloud":"aws"}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{answer: destroying(tc.state, []string{"docker_container.postgres"}, nil)}
			s, _ := stage(t, f)
			applied(t, s, tc.variables)
			_, err := s.Destroy(t.Context(), owner, time.Minute)
			if !errors.Is(err, terraform.ErrOwner) ||
				err.Error() != "Terraform state ownership differs from the cleanup journal; refusing destroy" {
				t.Fatalf("Destroy = %v", err)
			}
			if slices.Contains(f.verbs(), "destroy") {
				t.Error("a foreign state was destroyed")
			}
		})
	}
}

func TestUnitDestroyDestroysAnOwnedState(t *testing.T) {
	owned := shown([]map[string]any{
		resource("docker_container", map[string]any{"labels": dockerLabels(owner)}),
		resource("terraform_data", map[string]any{"input": map[string]any{"tags": map[string]any{"io.infraweave.lab.owner": owner}}}),
		{"mode": "data", "type": "aws_vpc", "values": map[string]any{"tags": map[string]any{"io.infraweave.lab.owner": "iw-lab-borrowed"}}},
	})
	for _, tc := range []struct {
		name      string
		remaining []string
		want      terraform.Destroyed
		line      string
	}{
		{name: "everything", want: terraform.Destroyed{State: "destroyed", EmptyState: true}, line: "aws      cluster: destroyed in 0s\n"},
		{
			name: "with resources left", remaining: []string{"terraform_data.cluster"},
			want: terraform.Destroyed{State: "destroyed"}, line: "aws      cluster: destroyed in 0s; 1 resources remain in state\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := &fake{answer: destroying(owned, []string{"docker_container.postgres", "terraform_data.cluster"}, tc.remaining)}
				s, printed := stage(t, f)
				applied(t, s, `{"ownership":{"owner":"`+owner+`"}}`)
				got, err := s.Destroy(t.Context(), owner, 20*time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				if got != tc.want {
					t.Errorf("Destroy = %+v, want %+v", got, tc.want)
				}
				if diff := cmp.Diff([]string{"state list", "show", "destroy", "state list"}, f.verbs()); diff != "" {
					t.Errorf("commands (-want +got):\n%s", diff)
				}
				destroy := f.calls[2].args
				if !slices.Contains(destroy, "-auto-approve") || !slices.Contains(destroy, "-var-file="+filepath.Join(s.Directory, "variables.tfvars.json")) {
					t.Errorf("destroy = %v", destroy)
				}
				for _, line := range []string{"aws      cluster: destroy (2 resources in state)\n", tc.line} {
					if !strings.Contains(printed.String(), line) {
						t.Errorf("printed %q, want %q", printed.String(), line)
					}
				}
			})
		})
	}
}

func TestUnitDestroyOfAStageWithNothingToDestroy(t *testing.T) {
	f := &fake{answer: destroying(shown(nil), nil, nil)}
	s, _ := stage(t, f)
	if got, err := s.Destroy(t.Context(), owner, time.Minute); err != nil ||
		got != (terraform.Destroyed{State: "never-applied", EmptyState: true}) {
		t.Errorf("Destroy of a stage never applied = %+v, %v", got, err)
	}
	if len(f.calls) != 0 {
		t.Errorf("ran %v", f.verbs())
	}
	s.Backend = []string{"bucket=iw-lab-state"}
	if got, err := s.Destroy(t.Context(), owner, time.Minute); err != nil ||
		got != (terraform.Destroyed{State: "empty", EmptyState: true}) {
		t.Errorf("Destroy of an empty remote state = %+v, %v", got, err)
	}
}

func TestUnitDestroyFailures(t *testing.T) {
	owned := shown(nil)
	t.Run("variables removed", func(t *testing.T) {
		f := &fake{answer: destroying(owned, []string{"terraform_data.cluster"}, nil)}
		s, _ := stage(t, f)
		applied(t, s, "")
		if _, err := s.Destroy(t.Context(), owner, time.Minute); !errors.Is(err, terraform.ErrVariablesRemoved) ||
			err.Error() != "aws cluster state is not empty but its variables were removed" {
			t.Errorf("Destroy = %v", err)
		}
	})
	for _, verb := range []string{"state", "show", "destroy"} {
		t.Run(verb+" fails", func(t *testing.T) {
			answer := destroying(owned, []string{"terraform_data.cluster"}, nil)
			calls := 0
			f := &fake{answer: func(args []string, stdout, stderr io.Writer) int {
				calls++
				if args[1] == verb && (verb != "state" || calls > 1) {
					return 1
				}
				return answer(args, stdout, stderr)
			}}
			s, _ := stage(t, f)
			applied(t, s, `{"owner":"`+owner+`"}`)
			if _, err := s.Destroy(t.Context(), owner, time.Minute); !errors.Is(err, terraform.ErrFailed) {
				t.Errorf("Destroy = %v", err)
			}
		})
	}
	t.Run("the first state list fails", func(t *testing.T) {
		s, _ := stage(t, &fake{answer: func([]string, io.Writer, io.Writer) int { return 1 }})
		applied(t, s, "")
		if _, err := s.Destroy(t.Context(), owner, time.Minute); !errors.Is(err, terraform.ErrFailed) {
			t.Errorf("Destroy = %v", err)
		}
	})
	t.Run("show is not JSON", func(t *testing.T) {
		s, _ := stage(t, &fake{answer: destroying("not json", []string{"terraform_data.cluster"}, nil)})
		applied(t, s, `{"owner":"`+owner+`"}`)
		if _, err := s.Destroy(t.Context(), owner, time.Minute); err == nil || !strings.Contains(err.Error(), "terraform show of aws cluster") {
			t.Errorf("Destroy = %v", err)
		}
	})
	t.Run("variables are not JSON", func(t *testing.T) {
		s, _ := stage(t, &fake{answer: destroying(owned, []string{"terraform_data.cluster"}, nil)})
		applied(t, s, "{")
		if _, err := s.Destroy(t.Context(), owner, time.Minute); err == nil || !strings.Contains(err.Error(), "terraform variables") {
			t.Errorf("Destroy = %v", err)
		}
	})
	t.Run("variables cannot be read", func(t *testing.T) {
		s, _ := stage(t, &fake{answer: destroying(owned, []string{"terraform_data.cluster"}, nil)})
		applied(t, s, "")
		if err := os.Mkdir(filepath.Join(s.Directory, "variables.tfvars.json"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Destroy(t.Context(), owner, time.Minute); err == nil || !strings.Contains(err.Error(), "terraform variables") {
			t.Errorf("Destroy = %v", err)
		}
	})
}

func TestUnitStateOwners(t *testing.T) {
	var value any
	if err := json.Unmarshal([]byte(`[{"tags":{"io.infraweave.lab.owner":"a","Name":"x"}},
		{"labels":[{"label":"io.infraweave.lab.owner","value":"b"}]},
		{"resource_labels":{"io_infraweave_lab_owner":"c"}}, {"annotations":{"io.infraweave.lab.owner":1}}, "d"]`), &value); err != nil {
		t.Fatal(err)
	}
	got := terraform.StateOwners(value)
	slices.Sort(got)
	if diff := cmp.Diff([]string{"a", "b", "c"}, got); diff != "" {
		t.Errorf("owners (-want +got):\n%s", diff)
	}
}

func TestUnitPlanSummaryNamesChangesWithoutValuesAndRedacts(t *testing.T) {
	plan := `{"resource_changes":[
		{"address":"aws_iam_role.ci[\"123456789012\"]","change":{"actions":["create"],"after":{"secret":"s3cr3t-password"}}},
		{"address":"terraform_data.kept","change":{"actions":["no-op"]}},
		{"address":"data.aws_caller_identity.this","change":{"actions":["read"]}},
		{"address":"terraform_data.moved","change":{"actions":["update"]}},
		{"address":"terraform_data.replaced","change":{"actions":["delete","create"]}},
		{"address":"terraform_data.gone","change":{"actions":["delete"]}}],
		"output_changes":{"zone":{"actions":["update"]},"account":{"actions":["create"],"after":"123456789012"},"same":{"actions":["no-op"]}}}`
	f := &fake{answer: func(args []string, stdout, stderr io.Writer) int {
		if args[1] == "show" {
			if args[4] != filepath.Join(filepath.Dir(args[4]), "deployment.tfplan") {
				return 3
			}
			_, _ = io.WriteString(stdout, plan)
			return 0
		}
		return planning("{}")(args, stdout, stderr)
	}}
	s, _ := stage(t, f)
	if err := s.Plan(t.Context(), map[string]string{"password": "s3cr3t-password"}); err != nil {
		t.Fatal(err)
	}
	got, err := s.PlanSummary(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := terraform.Summary{
		Add: 2, Change: 1, Destroy: 2,
		Resources: []string{
			`aws_iam_role.ci["[account_id]"]: create`, "terraform_data.moved: update",
			"terraform_data.replaced: delete, create", "terraform_data.gone: delete",
		},
		Outputs: []string{"account: create", "zone: update"},
	}
	if diff := cmp.Diff(want, got); diff != "" {
		t.Errorf("summary (-want +got):\n%s", diff)
	}
	text := got.String()
	if !strings.HasPrefix(text, "Plan: 2 to add, 1 to change, 2 to destroy.\n") || !strings.Contains(text, "output zone: update\n") {
		t.Errorf("summary text = %q", text)
	}
	for _, leaked := range []string{"s3cr3t-password", "123456789012"} {
		if strings.Contains(text, leaked) {
			t.Errorf("the summary carries %q", leaked)
		}
	}

	f.answer = func([]string, io.Writer, io.Writer) int { return 1 }
	if _, err := s.PlanSummary(t.Context()); !errors.Is(err, terraform.ErrFailed) {
		t.Errorf("PlanSummary of a failed show = %v", err)
	}
	f.answer = func(_ []string, stdout, _ io.Writer) int { _, _ = io.WriteString(stdout, "["); return 0 }
	if _, err := s.PlanSummary(t.Context()); err == nil || !strings.Contains(err.Error(), "terraform plan of aws cluster") {
		t.Errorf("PlanSummary of a plan that is not JSON = %v", err)
	}
	if _, err := s.Output(t.Context(), "cluster"); err == nil || !strings.Contains(err.Error(), "the output is not JSON") {
		t.Errorf("Output that is not JSON = %v", err)
	}
	f.answer = func([]string, io.Writer, io.Writer) int { return 1 }
	if _, err := s.Output(t.Context(), "cluster"); !errors.Is(err, terraform.ErrFailed) {
		t.Errorf("Output of a failed command = %v", err)
	}
}

func TestUnitVersion(t *testing.T) {
	for _, tc := range []struct {
		name, out string
		code      int
		want      string
		err       error
	}{
		{name: "stable", out: `{"terraform_version":"1.17.2","platform":"linux_amd64"}`, want: "1.17.2"},
		{name: "prerelease", out: `{"terraform_version":"1.18.0-alpha20261201"}`, err: terraform.ErrUnstable},
		{name: "not JSON", out: "Terraform v1.17.2"},
		{name: "fails", code: 1, err: command.ErrExit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{answer: func(args []string, stdout, _ io.Writer) int {
				if !slices.Equal(args, []string{"version", "-json"}) {
					return 4
				}
				_, _ = io.WriteString(stdout, tc.out)
				return tc.code
			}}
			got, err := terraform.Version(t.Context(), f, "terraform")
			if tc.want != "" {
				if err != nil || got != tc.want {
					t.Errorf("Version = %q, %v", got, err)
				}
				return
			}
			if err == nil || tc.err != nil && !errors.Is(err, tc.err) {
				t.Errorf("Version = %q, %v, want %v", got, err, tc.err)
			}
		})
	}
	if _, err := terraform.Version(t.Context(), nil, filepath.Join(t.TempDir(), "terraform")); err == nil {
		t.Error("Version of a missing executable passed")
	}
}

func TestUnitReadFailure(t *testing.T) {
	dir := t.TempDir()
	write := func(text string) string {
		path := filepath.Join(dir, "terraform.log")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if summary, excerpt := terraform.ReadFailure(filepath.Join(dir, "missing.log"), 0); summary != "" || excerpt != nil {
		t.Errorf("an unreadable log = %q, %v", summary, excerpt)
	}
	if summary, excerpt := terraform.ReadFailure(dir, 0); summary != "" || excerpt != nil {
		t.Errorf("a directory = %q, %v", summary, excerpt)
	}
	if summary, excerpt := terraform.ReadFailure(write(""), 0); summary != "" || len(excerpt) != 0 {
		t.Errorf("an empty log = %q, %v", summary, excerpt)
	}
	many := make([]string, 0, 50)
	for i := range 50 {
		many = append(many, "line "+strings.Repeat("x", i))
	}
	summary, excerpt := terraform.ReadFailure(write(strings.Join(many, "\r\n")+"\r\n"), 0)
	if summary != "" || !slices.Equal(excerpt, many[10:]) {
		t.Errorf("a log without an error = %q, %d lines", summary, len(excerpt))
	}
	lines := append(slices.Clone(many[:20]), "Error: Unsupported argument", "", "  on main.tf line 3:", "   3:   colour = 1", "")
	lines = append(lines, many...)
	summary, excerpt = terraform.ReadFailure(write(strings.Join(lines, "\n")), 0)
	if summary != "Unsupported argument ("+strings.Join(strings.Fields(strings.Join(many, "\n")), " ")[:300]+")" {
		t.Errorf("summary = %q", summary)
	}
	if len(excerpt) != 50 || excerpt[10] != "Error: Unsupported argument" {
		t.Errorf("excerpt has %d lines from %q", len(excerpt), excerpt[10])
	}
	summary, _ = terraform.ReadFailure(write("Error: only\n"), 0)
	if summary != "only" {
		t.Errorf("an error without detail = %q", summary)
	}
}

func writeFailureLog(t *testing.T, text string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "terraform.log")
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestUnitAFailureIsSummarisedByItsDetailsFirstSentence(t *testing.T) {
	log := `bitbucket_repository.lab["other"]: Creating...
bitbucket_repository.lab["lab"]: Creation complete after 5s [id=<workspace>/infraweave-lab-example]

Error: Provider produced inconsistent result after apply

When applying changes to bitbucket_repository.lab["other"], provider
"provider[\"registry.terraform.io/drfaust92/bitbucket\"]" produced an
unexpected new value: Root object was present, but now absent.

This is a bug in the provider, which should be reported in the provider's own
issue tracker.
`
	summary, _ := terraform.ReadFailure(writeFailureLog(t, log), 0)
	want := `Provider produced inconsistent result after apply (When applying changes to bitbucket_repository.lab["other"], ` +
		`provider "provider[\"registry.terraform.io/drfaust92/bitbucket\"]" produced an unexpected new value: ` +
		`Root object was present, but now absent.)`
	if summary != want {
		t.Errorf("summary = %q, want %q", summary, want)
	}
}

func TestUnitAMultiParagraphErrorKeepsOnlyItsFirstParagraph(t *testing.T) {
	log := "Error: Invalid value\n\n  on main.tf line 3, in resource \"x\" \"y\":\n   3:   a = 1\n\nthe value\nis wrong\n\nA second paragraph.\n"
	summary, _ := terraform.ReadFailure(writeFailureLog(t, log), 0)
	if want := "Invalid value (the value is wrong)"; summary != want {
		t.Errorf("summary = %q, want %q", summary, want)
	}
}

// A remote backend without the stage's state object makes Terraform's
// state list fail with "No state file was found!" and no "Error:" line:
// StateList lists nothing, prints no failure, and Destroy finds the state
// empty, while any other failure of state list still fails.
func TestUnitARemoteBackendWithoutStateListsNothing(t *testing.T) {
	noState := func(args []string, _, stderr io.Writer) int {
		if args[1] == "state" {
			_, _ = io.WriteString(stderr, "\x1b[31mNo state file was found!\n\nState management commands require a state file.\x1b[0m\x1b[0m\n")
			return 1
		}
		return 0
	}
	s, printed := stage(t, &fake{answer: noState})
	s.Backend = []string{"bucket=iw-lab-state"}
	if listed, err := s.StateList(t.Context()); err != nil || len(listed) != 0 {
		t.Errorf("StateList = %v, %v; want nothing", listed, err)
	}
	if got, err := s.Destroy(t.Context(), owner, time.Minute); err != nil || got != (terraform.Destroyed{State: "empty", EmptyState: true}) {
		t.Errorf("Destroy = %+v, %v; want empty", got, err)
	}
	if strings.Contains(printed.String(), "failed") {
		t.Errorf("progress reports a failure:\n%s", printed.String())
	}

	other, _ := stage(t, &fake{answer: func(args []string, _, stderr io.Writer) int {
		_, _ = io.WriteString(stderr, "\nError: No valid credential sources found\n\n")
		return 1
	}})
	other.Backend = []string{"bucket=iw-lab-state"}
	if _, err := other.StateList(t.Context()); !errors.Is(err, terraform.ErrFailed) {
		t.Errorf("StateList without credentials = %v, want ErrFailed", err)
	}
}
