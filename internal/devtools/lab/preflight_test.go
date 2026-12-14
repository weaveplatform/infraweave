package lab

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// preflight prints review.json, writes it to --directory, and exits
// non-zero when the review found a problem; an unknown hosting environment
// or capability profile starts no review.
func TestUnitPreflightCommandPrintsTheReviewAndFailsOnAProblem(t *testing.T) {
	t.Setenv(ciidentity.RequestURLVariable, "")
	t.Setenv("LAB_GITHUB_ORGANIZATION", "")
	t.Setenv(githubapp.EnvAppID, "")
	tl, _ := labTools(t, repository(t))
	tl.cloudProviders = func() *provider.Registry {
		r := &provider.Registry{}
		for _, cloud := range []string{"aws", "azure", "gcp"} {
			r.Register(fake.New(cloud, &fake.Cloud{Directory: t.TempDir()}))
		}
		return r
	}
	dir := filepath.Join(t.TempDir(), "review")
	out, errOut, code := runWith(t, tl, "preflight", "--hosting-environment", "aws", "--capability-profile", "cross-cloud-workers",
		"--directory", dir, "--job-timeout-minutes", "300")
	if code == 0 {
		t.Fatalf("a run without inputs passed preflight:\n%s", out)
	}
	var rv managedcloudplatform.Review
	if err := json.Unmarshal([]byte(out), &rv); err != nil {
		t.Fatalf("preflight printed no review: %v\n%s\n%s", err, out, errOut)
	}
	if rv.Passed || rv.HostingEnvironment != "aws" || len(rv.Clouds) != 3 || rv.Clouds["gcp"].Inputs != "no private inputs file was supplied" {
		t.Errorf("review = %s", out)
	}
	written, err := repofiles.Read(t, filepath.Join(dir, managedcloudplatform.ReviewFile))
	if err != nil || string(written) != out {
		t.Errorf("review.json (%v) differs from what preflight printed", err)
	}
	if !strings.Contains(errOut, "preflight owner iw-lab-") || !strings.Contains(errOut, "managed cloud platform preflight failed") ||
		!slices.ContainsFunc(rv.Lines(), func(l string) bool { return strings.Contains(errOut, l) }) {
		t.Errorf("preflight's standard error = %s", errOut)
	}
	for _, args := range [][]string{
		{"preflight", "--hosting-environment", "local-machine", "--directory", t.TempDir()},
		{"preflight", "--hosting-environment", "aws", "--capability-profile", "another-profile", "--directory", t.TempDir()},
		{"preflight", "--hosting-environment", "aws"},
	} {
		out, errOut, code := runWith(t, tl, args...)
		if code == 0 || out != "" || !strings.Contains(errOut, "infraweave-lab preflight") {
			t.Errorf("%v: %d, %q, %q", args, code, out, errOut)
		}
	}
}
