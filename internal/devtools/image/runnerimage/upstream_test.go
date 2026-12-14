package runnerimage

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

const since = "2026-11-20T00:00:00Z"

func TestUnitFetchRetriesThrottlingAndServerErrorsTwice(t *testing.T) {
	for _, status := range []int{429, 500, 502, 503, 504} {
		f := newFakeUpstream(t)
		f.sums("terraform", "1.17.4", strings.Repeat("a", 64))
		path, _ := checksumFile("terraform", "1.17.4")
		f.statuses[path] = []int{status, status}
		u := f.upstream("")
		if _, err := u.Checksums(t.Context(), "terraform", "1.17.4"); err != nil {
			t.Errorf("%d twice, then served: %v", status, err)
		}
		if want := []time.Duration{time.Second, 2 * time.Second}; !slices.Equal(f.slept, want) {
			t.Errorf("%d: slept %v; want %v", status, f.slept, want)
		}
		f.statuses[path] = []int{status, status, status}
		if _, err := u.Checksums(t.Context(), "terraform", "1.17.4"); err == nil || !strings.Contains(err.Error(), path) ||
			!errors.Is(err, ErrRunnerImage) {
			t.Errorf("%d three times: %v; want the third failure, naming the URL", status, err)
		}
		if got := len(f.requests()); got != 6 {
			t.Errorf("%d: %d requests; want 3 and 3", status, got)
		}
	}
}

func TestUnitFetchRetriesATransportError(t *testing.T) {
	f := newFakeUpstream(t)
	u := f.upstream("")
	u.HashiCorp = "http://127.0.0.1:1"
	if _, err := u.Checksums(t.Context(), "terraform", "1.17.4"); err == nil {
		t.Fatal("a refused connection succeeded")
	}
	if want := []time.Duration{time.Second, 2 * time.Second}; !slices.Equal(f.slept, want) {
		t.Errorf("slept %v; want %v", f.slept, want)
	}
}

func TestUnitFetchFailsAtOnceOnAClientError(t *testing.T) {
	for _, status := range []int{400, 403, 404} {
		f := newFakeUpstream(t)
		path, _ := checksumFile("pulumi", "3.281.0")
		f.statuses[path] = []int{status}
		if _, err := f.upstream("").Checksums(t.Context(), "pulumi", "3.281.0"); err == nil ||
			!strings.Contains(err.Error(), "unexpected status "+strconv.Itoa(status)) {
			t.Errorf("%d: %v; want a failed status", status, err)
		}
		if len(f.slept) != 0 || len(f.requests()) != 1 {
			t.Errorf("%d: slept %v over %d requests; want one request", status, f.slept, len(f.requests()))
		}
	}
}

func TestUnitFetchSendsTheTokenOnlyToTheGitHubAPI(t *testing.T) {
	f := newFakeUpstream(t)
	f.pages["hashicorp/terraform"] = [][]release{{{TagName: "v1.17.4", PublishedAt: "2026-12-01T00:00:00Z"}}}
	f.sums("opentofu", "1.13.12", strings.Repeat("b", 64))
	f.ansible["2.22.2"] = []map[string]any{{"yanked": false, "upload_time_iso_8601": "2026-12-01T00:00:00Z"}}
	u := f.upstream("the-token")
	if _, err := u.Releases(t.Context(), "terraform", since); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Checksums(t.Context(), "opentofu", "1.13.12"); err != nil {
		t.Fatal(err)
	}
	if _, err := u.Releases(t.Context(), "ansible", since); err != nil {
		t.Fatal(err)
	}
	for path, auth := range f.auth {
		want := ""
		if path == "/graphql" {
			want = "Bearer the-token"
		}
		if auth != want {
			t.Errorf("%s: Authorization %q; want %q", path, auth, want)
		}
	}
	if len(f.auth) != 3 {
		t.Errorf("requests %v", f.requests())
	}
	f.auth = map[string]string{}
	if _, err := f.upstream("").Releases(t.Context(), "terraform", since); err != nil || f.auth["/graphql"] != "" {
		t.Errorf("without a token: %v, Authorization %q", err, f.auth["/graphql"])
	}
}

func TestUnitReleasesFollowEveryPageAndSkipDraftsPrereleasesAndOldOnes(t *testing.T) {
	f := newFakeUpstream(t)
	after := "2026-12-01T00:00:00Z"
	f.pages["gruntwork-io/terragrunt"] = [][]release{
		{
			{TagName: "v1.2.6", PublishedAt: after},
			{TagName: "v1.3.0-rc1", PublishedAt: after},
			{TagName: "v1.2.7", PublishedAt: after, IsDraft: true},
			{TagName: "v1.2.8", PublishedAt: after, IsPrerelease: true},
		},
		{
			{TagName: "v1.2.5", PublishedAt: since},
			{TagName: "1.1.9", PublishedAt: after},
		},
		{{TagName: "v1.10.0", PublishedAt: after}},
	}
	got, err := f.upstream("").Releases(t.Context(), "terragrunt", since)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"1.2.6", "1.1.9", "1.10.0"}; !slices.Equal(got, want) {
		t.Errorf("releases %v; want %v", got, want)
	}
	if n := len(f.requests()); n != 3 {
		t.Errorf("%d requests; want one per page", n)
	}
	for tool, repo := range map[string]string{"opentofu": "opentofu/opentofu", "pulumi": "pulumi/pulumi"} {
		f.pages[repo] = [][]release{{{TagName: "v9.0.0", PublishedAt: after}}}
		if got, err := f.upstream("").Releases(t.Context(), tool, since); err != nil || !slices.Equal(got, []string{"9.0.0"}) {
			t.Errorf("%s: %v, %v", tool, got, err)
		}
	}
	if got, err := f.upstream("").Releases(t.Context(), "terraform", since); err != nil || len(got) != 0 || got == nil {
		t.Errorf("no releases: %#v, %v; want an empty list", got, err)
	}
}

func TestUnitReleasesRefuseAPaginationThatMakesNoProgress(t *testing.T) {
	f := newFakeUpstream(t)
	f.stuck = true
	_, err := f.upstream("").Releases(t.Context(), "pulumi", since)
	wantError(t, "a repeated cursor", err, "GitHub release pagination made no progress")
	f.stuck = false
	f.errors = []map[string]any{{"message": "rate limited"}}
	_, err = f.upstream("").Releases(t.Context(), "pulumi", since)
	wantError(t, "GraphQL errors", err, `GitHub release discovery failed: [{"message":"rate limited"}]`)
	_, err = f.upstream("").Releases(t.Context(), "test-support", since)
	wantError(t, "a kind without a tool", err, "test-support is no upstream tool")
}

func TestUnitReleasesOfAnsibleSkipYankedAndOldUploads(t *testing.T) {
	f := newFakeUpstream(t)
	newer, older := "2026-12-01T00:00:00Z", "2026-11-01T00:00:00Z"
	f.ansible = map[string][]map[string]any{
		"2.22.2":   {{"yanked": false, "upload_time_iso_8601": newer}},
		"2.21.8":   {{"yanked": true, "upload_time_iso_8601": newer}, {"yanked": false, "upload_time_iso_8601": newer}},
		"2.20.13":  {{"yanked": true, "upload_time_iso_8601": newer}},
		"2.19.9":   {{"yanked": false, "upload_time_iso_8601": older}},
		"2.23.0b1": {{"yanked": false, "upload_time_iso_8601": newer}},
		"2.18.0":   {},
		"2.10.0":   {{"upload_time_iso_8601": newer}},
	}
	got, err := f.upstream("").Releases(t.Context(), "ansible", since)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"2.10.0", "2.21.8", "2.22.2"}; !slices.Equal(got, want) {
		t.Errorf("releases %v; want %v", got, want)
	}
	if want := []string{"GET /pypi/ansible-core/json"}; !slices.Equal(f.requests(), want) {
		t.Errorf("requests %v; want %v", f.requests(), want)
	}
}

func TestUnitChecksumsReadBothArchitecturesForEachTool(t *testing.T) {
	sum := strings.Repeat("c", 64)
	for _, row := range []struct {
		tool, path string
		want       map[string]string
	}{
		{
			"terraform", "/terraform/1.17.4/terraform_1.17.4_SHA256SUMS",
			map[string]string{"terraform_1.17.4_linux_amd64.zip": sum, "terraform_1.17.4_linux_arm64.zip": sum},
		},
		{
			"opentofu", "/opentofu/opentofu/releases/download/v1.17.4/tofu_1.17.4_SHA256SUMS",
			map[string]string{"tofu_1.17.4_linux_amd64.zip": sum, "tofu_1.17.4_linux_arm64.zip": sum},
		},
		{
			"terragrunt", "/gruntwork-io/terragrunt/releases/download/v1.17.4/SHA256SUMS",
			map[string]string{"terragrunt_linux_amd64": sum, "terragrunt_linux_arm64": sum},
		},
		{
			"pulumi", "/pulumi/pulumi/releases/download/v1.17.4/pulumi-1.17.4-checksums.txt",
			map[string]string{"pulumi-v1.17.4-linux-x64.tar.gz": sum, "pulumi-v1.17.4-linux-arm64.tar.gz": sum},
		},
	} {
		f := newFakeUpstream(t)
		lines := make([]string, 0, len(row.want)+3)
		for name, s := range row.want {
			lines = append(lines, s+" *"+name)
		}
		lines = append(lines, strings.Repeat("d", 64)+"  "+row.tool+"_darwin_arm64.zip", "a line of three fields", "")
		f.files[row.path] = strings.Join(lines, "\r\n")
		got, err := f.upstream("").Checksums(t.Context(), row.tool, "1.17.4")
		if err != nil {
			t.Errorf("%s: %v", row.tool, err)
			continue
		}
		if !reflect.DeepEqual(got, row.want) {
			t.Errorf("%s: %v; want %v", row.tool, got, row.want)
		}
		if want := []string{"GET " + row.path}; !slices.Equal(f.requests(), want) {
			t.Errorf("%s: requests %v; want %v", row.tool, f.requests(), want)
		}
	}
}

func TestUnitChecksumsRefuseAMissingOrMalformedSum(t *testing.T) {
	f := newFakeUpstream(t)
	path, names := checksumFile("terraform", "1.17.4")
	u := f.upstream("")
	f.files[path] = strings.Repeat("a", 64) + "  " + names[0] + "\n"
	_, err := u.Checksums(t.Context(), "terraform", "1.17.4")
	wantError(t, "a missing architecture", err, "terraform 1.17.4: invalid upstream checksum")
	f.files[path] = strings.Repeat("a", 64) + "  " + names[0] + "\n" + strings.Repeat("A", 64) + "  " + names[1] + "\n"
	_, err = u.Checksums(t.Context(), "terraform", "1.17.4")
	wantError(t, "an upper-case sum", err, "terraform 1.17.4: invalid upstream checksum")
	_, err = u.Checksums(t.Context(), "ansible", "2.22.1")
	wantError(t, "ansible", err, "ansible publishes no checksums")
}

func TestUnitTheZeroUpstreamReadsThePublicServices(t *testing.T) {
	u := Upstream{}.resolved()
	if u.GitHubAPI != "https://api.github.com" || u.GitHub != "https://github.com" ||
		u.HashiCorp != "https://releases.hashicorp.com" || u.PyPI != "https://pypi.org" ||
		u.DockerHub != "https://hub.docker.com" || u.Client.Timeout != 30*time.Second || u.Sleep == nil {
		t.Errorf("zero Upstream resolves to %+v", u)
	}
}
