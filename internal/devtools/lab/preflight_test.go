package lab

import (
	"encoding/json"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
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

func TestUnitReapFailsBeforeAnyCloudWithoutTheOrganizationOrToken(t *testing.T) {
	for _, tc := range []struct{ organization, token, want string }{
		{"", "token", "LAB_GITHUB_ORGANIZATION"},
		{"organization", "", "LAB_GITHUB_ADMIN_TOKEN"},
	} {
		t.Setenv("LAB_GITHUB_ORGANIZATION", tc.organization)
		t.Setenv("LAB_GITHUB_ADMIN_TOKEN", tc.token)
		tl, _ := labTools(t, repository(t))
		tl.cloudProviders = func() *provider.Registry {
			r := &provider.Registry{}
			p := fake.New("aws", &fake.Cloud{Directory: t.TempDir()})
			p.Unavailable("LabResources")
			r.Register(p)
			return r
		}
		out, errOut, code := runWith(t, tl, "reap", "--run-state", "file:///unused", "--directory", filepath.Join(t.TempDir(), "reap"))
		if code == 0 || out != "" || !strings.Contains(errOut, tc.want) || strings.Contains(errOut, "lab resources") {
			t.Errorf("without %s: code %d, output %q, error %q", tc.want, code, out, errOut)
		}
		t.Setenv("LAB_GITHUB_ORGANIZATION", "organization")
		t.Setenv("LAB_GITHUB_ADMIN_TOKEN", "token")
		_, errOut, code = runWith(t, tl, "reap", "--run-state", "file:///unused", "--directory", filepath.Join(t.TempDir(), "reap"))
		if code == 0 || strings.Contains(errOut, tc.want) || !strings.Contains(errOut, "--cloud-identifiers") {
			t.Errorf("with both set the command stops at %q (code %d), want its next check", errOut, code)
		}
	}
}

// --coverage and --cover-images reach the managed cloud platform: a
// coverage run whose images.json lacks the worker's -cover image fails
// preflight, naming the target and the publications to dispatch.
func TestUnitPreflightOfACoverageRunReadsTheCoverImages(t *testing.T) {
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
	images := filepath.Join(t.TempDir(), "images.json")
	if err := (image.Images{Schema: image.ImagesSchema, Images: map[string]string{
		image.TargetServerCover: "ghcr.io/weaveplatform/infraweave@sha256:" + strings.Repeat("6", 64),
	}}).Write(images); err != nil {
		t.Fatal(err)
	}
	out, errOut, code := runWith(t, tl, "preflight", "--hosting-environment", "aws", "--capability-profile", "cross-cloud-workers",
		"--directory", filepath.Join(t.TempDir(), "review"), "--job-timeout-minutes", "300", "--coverage", "--cover-images", images)
	var rv managedcloudplatform.Review
	if err := json.Unmarshal([]byte(out), &rv); code == 0 || err != nil {
		t.Fatalf("preflight = %d, %v\n%s\n%s", code, err, out, errOut)
	}
	problems := strings.Join(rv.Release.Problems, "\n")
	if !strings.Contains(problems, "images.json holds no "+image.TargetWorkerCover) || strings.Contains(problems, image.TargetServerCover) ||
		!strings.Contains(problems, inputs.CoverImagesDispatch) {
		t.Errorf("release problems = %s", problems)
	}
}
