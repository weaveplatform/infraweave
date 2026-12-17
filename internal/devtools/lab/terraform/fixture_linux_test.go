package terraform_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/deps"
)

// clusterRoot is a cluster stage built from terraform_data, so init, plan,
// apply, output, show and destroy are Terraform's own and no provider is
// downloaded. fail adds a resource whose provisioner fails after it
// prints its command's output.
const clusterRoot = `
terraform {
  backend "local" {}
}
variable "ownership" {
  type = object({ owner = string, capability_profile = string, expires_at = string, labels = map(string) })
}
variable "name" { type = string }
variable "token" { type = string }
variable "fail" {
  type    = bool
  default = false
}
resource "terraform_data" "cluster" {
  input = { name = var.name, tags = { "io.infraweave.lab.owner" = var.ownership.owner } }
}
resource "terraform_data" "failure" {
  count      = var.fail ? 1 : 0
  depends_on = [terraform_data.cluster]
  provisioner "local-exec" {
    command = "echo connecting with ${var.token}; exit 1"
  }
}
output "cluster" {
  value = { owner = var.ownership.owner, name = terraform_data.cluster.output.name }
}
`

const token = "fixture-token-0123456789"

// fixture is a stage of clusterRoot in a new directory clouds/aws/cluster,
// run by the pinned Terraform release.
func fixture(t *testing.T) (*terraform.Stage, *bytes.Buffer) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	d := &deps.Dependencies{}
	t.Cleanup(func() { _ = d.Close(context.Background()) })
	bin, err := d.Tool(ctx, deps.Terraform, runtime.GOARCH)
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	root := filepath.Join(base, "root")
	dir := filepath.Join(base, "clouds", "aws", "cluster")
	for _, d := range []string{root, dir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "main.tf"), []byte(clusterRoot), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &evidence.Redactor{}
	r.Secret(token, "[redacted fixture token]")
	var printed bytes.Buffer
	return &terraform.Stage{
		Directory: dir, Root: root, Terraform: bin,
		Progress: evidence.NewProgress(&printed, r), Redactor: r,
	}, &printed
}

func variables(owner, name string, fail bool) map[string]any {
	return map[string]any{
		"ownership": map[string]any{
			"owner": owner, "capability_profile": "aws/cross-cloud-workers", "expires_at": "2026-12-02T12:00:00Z",
			"labels": map[string]string{"io.infraweave.lab.owner": owner},
		},
		"name": name, "token": token, "fail": fail,
	}
}

func TestAccStageDestroysOnlyTheStateItsOwnerApplied(t *testing.T) {
	s, printed := fixture(t)
	version, err := terraform.Version(t.Context(), nil, s.Terraform)
	if err != nil || version != deps.Terraform.Version {
		t.Fatalf("Version = %q, %v", version, err)
	}
	out, err := s.Up(t.Context(), terraform.Up{Variables: variables(owner, "fixture-cluster", false), Bound: 5 * time.Minute, Output: "cluster"})
	if err != nil {
		t.Fatal(err)
	}
	var cluster struct {
		Owner string `json:"owner"`
		Name  string `json:"name"`
	}
	if err := json.Unmarshal(out, &cluster); err != nil || cluster.Owner != owner || cluster.Name != "fixture-cluster" {
		t.Fatalf("output = %s, %v", out, err)
	}

	if _, err := s.Destroy(t.Context(), "iw-lab-foreign", 5*time.Minute); !errors.Is(err, terraform.ErrOwner) {
		t.Fatalf("Destroy by another owner = %v", err)
	}
	if listed, err := s.StateList(t.Context()); err != nil || len(listed) != 1 {
		t.Fatalf("state after a refused destroy = %v, %v", listed, err)
	}
	got, err := s.Destroy(t.Context(), owner, 5*time.Minute)
	if err != nil || got != (terraform.Destroyed{State: "destroyed", EmptyState: true}) {
		t.Fatalf("Destroy by its owner = %+v, %v", got, err)
	}
	if listed, err := s.StateList(t.Context()); err != nil || len(listed) != 0 {
		t.Errorf("state after destroy = %v, %v", listed, err)
	}
	for _, line := range []string{"aws      cluster: apply (bound 5m00s)", "aws      cluster: destroy (1 resources in state)"} {
		if !strings.Contains(printed.String(), line) {
			t.Errorf("printed %q, want %q", printed.String(), line)
		}
	}
}

func TestAccFailedApplyCarriesTerraformsErrorRedacted(t *testing.T) {
	s, printed := fixture(t)
	_, err := s.Up(t.Context(), terraform.Up{Variables: variables(owner, "fixture-cluster", true), Bound: 5 * time.Minute, Output: "cluster"})
	var failure *terraform.Failure
	if !errors.As(err, &failure) {
		t.Fatalf("Up = %v, want a Failure", err)
	}
	if !strings.HasPrefix(err.Error(), "Terraform apply failed in aws cluster: local-exec provisioner error") {
		t.Errorf("error = %q", err.Error())
	}
	excerpt := strings.Join(failure.Excerpt, "\n")
	if !strings.Contains(excerpt, "Error: local-exec provisioner error") || !strings.Contains(excerpt, "[redacted fixture token]") {
		t.Errorf("excerpt:\n%s", excerpt)
	}
	for _, text := range []string{err.Error(), excerpt, printed.String()} {
		if strings.Contains(text, token) {
			t.Errorf("the token reached %q", text)
		}
	}
	if !strings.Contains(printed.String(), "::group::aws cluster apply: Terraform log excerpt") {
		t.Errorf("printed %q", printed.String())
	}
	if got, err := s.Destroy(t.Context(), owner, 5*time.Minute); err != nil || !got.EmptyState {
		t.Errorf("Destroy after a partial apply = %+v, %v", got, err)
	}
}

func TestAccApplyOfASavedPlanAppliesThatPlanAndNothingElse(t *testing.T) {
	s, _ := fixture(t)
	if err := s.Init(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := s.Plan(t.Context(), variables(owner, "planned", false)); err != nil {
		t.Fatal(err)
	}
	summary, err := s.PlanSummary(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if summary.Add != 1 || summary.Change != 0 || summary.Destroy != 0 ||
		strings.Join(summary.Resources, ";") != "terraform_data.cluster: create" ||
		strings.Join(summary.Outputs, ";") != "cluster: create" {
		t.Errorf("summary = %+v", summary)
	}
	if strings.Contains(summary.String(), token) || strings.Contains(summary.String(), "planned") {
		t.Errorf("the summary carries a value: %q", summary.String())
	}
	// What the stage would plan now differs from the saved plan.
	raw, err := json.Marshal(variables(owner, "changed", true))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.Directory, terraform.VariablesFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Apply(t.Context(), 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	out, err := s.Output(t.Context(), "cluster")
	if err != nil || !strings.Contains(string(out), `"name":"planned"`) {
		t.Errorf("output = %s, %v", out, err)
	}
	if listed, err := s.StateList(t.Context()); err != nil || strings.Join(listed, ";") != "terraform_data.cluster" {
		t.Errorf("state = %v, %v", listed, err)
	}
	if err := s.Apply(t.Context(), 5*time.Minute); err == nil {
		t.Error("a saved plan applied twice")
	}
	if got, err := s.Destroy(t.Context(), owner, 5*time.Minute); err != nil || !got.EmptyState {
		t.Errorf("Destroy = %+v, %v", got, err)
	}
}
