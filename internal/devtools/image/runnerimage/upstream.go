package runnerimage

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The public services the zero Upstream reads.
const (
	gitHubAPI = "https://api.github.com"
	gitHub    = "https://github.com"
	hashiCorp = "https://releases.hashicorp.com"
	pyPI      = "https://pypi.org"
	dockerHub = "https://hub.docker.com"
)

// userAgent names the updater to the upstream services.
const userAgent = "infraweave-runner-image-updater"

// fetchTimeout bounds one request of an Upstream without a Client.
const fetchTimeout = 30 * time.Second

// attempts is how often fetch tries a request whose failure may pass.
const attempts = 3

// UpstreamTools are the tools whose releases the updater follows, in the
// order it reads them.
var UpstreamTools = []string{"terraform", "opentofu", terragrunt, "pulumi", "ansible"}

// repositories are the GitHub repositories whose releases are a tool's.
var repositories = map[string][2]string{
	"terraform": {"hashicorp", "terraform"}, "opentofu": {"opentofu", "opentofu"},
	terragrunt: {"gruntwork-io", "terragrunt"}, "pulumi": {"pulumi", "pulumi"},
}

// releasesQuery reads release metadata only, not every release's assets,
// a page of 100 at a time.
const releasesQuery = `query($owner:String!,$name:String!,$after:String){
      repository(owner:$owner,name:$name){ releases(first:100,after:$after){
        nodes{tagName isDraft isPrerelease publishedAt}
        pageInfo{hasNextPage endCursor}
      }}
    }`

// Upstream is where releases and checksums are read. The zero value's
// URLs are the public services'; tests point them at a chi server.
type Upstream struct {
	// Client sends the requests; nil is a client with a 30 s timeout.
	Client *http.Client
	// GitHubAPI, GitHub, HashiCorp, PyPI and DockerHub are the services'
	// base URLs, without a trailing slash; empty is the public service's.
	GitHubAPI, GitHub, HashiCorp, PyPI, DockerHub string
	// Token is a GitHub token, sent only to GitHubAPI; the GraphQL API
	// refuses anonymous requests.
	Token string
	// Sleep waits between attempts; nil is time.Sleep.
	Sleep func(time.Duration)
}

// resolved is u with its empty fields replaced by their defaults.
func (u Upstream) resolved() Upstream {
	u.GitHubAPI = cmp.Or(u.GitHubAPI, gitHubAPI)
	u.GitHub = cmp.Or(u.GitHub, gitHub)
	u.HashiCorp = cmp.Or(u.HashiCorp, hashiCorp)
	u.PyPI = cmp.Or(u.PyPI, pyPI)
	u.DockerHub = cmp.Or(u.DockerHub, dockerHub)
	if u.Client == nil {
		u.Client = &http.Client{Timeout: fetchTimeout}
	}
	if u.Sleep == nil {
		u.Sleep = time.Sleep
	}
	return u
}

// errStatus is a response whose status is a failure.
var errStatus = errors.New("unexpected status")

// retried reports whether a response of status may succeed when asked
// again: throttling and the server errors of an overloaded or restarting
// service.
func retried(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusInternalServerError, http.StatusBadGateway,
		http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

// fetch GETs url, or POSTs payload as JSON when it is not nil, and returns
// the body. A transport failure or a retried status is tried again after
// 1 s and then 2 s; another failed status fails at once, and the third
// failure is returned.
func (u Upstream) fetch(ctx context.Context, url string, payload any) ([]byte, error) {
	u = u.resolved()
	var body []byte
	if payload != nil {
		var err error
		if body, err = json.Marshal(payload); err != nil {
			return nil, fmt.Errorf("%w: %s: %w", ErrRunnerImage, url, err)
		}
	}
	var last error
	for attempt := range attempts {
		raw, again, err := u.once(ctx, url, body)
		if err == nil {
			return raw, nil
		}
		last = err
		if !again || attempt == attempts-1 || ctx.Err() != nil {
			break
		}
		u.Sleep(time.Duration(1<<attempt) * time.Second)
	}
	return nil, fmt.Errorf("%w: %s: %w", ErrRunnerImage, url, last)
}

// once sends one request of fetch and reports whether its failure is worth
// another attempt.
func (u Upstream) once(ctx context.Context, url string, body []byte) (raw []byte, again bool, err error) {
	method := http.MethodGet
	var reader io.Reader
	if body != nil {
		method, reader = http.MethodPost, bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, reader)
	if err != nil {
		return nil, false, err //nolint:wrapcheck // fetch names the URL
	}
	req.Header.Set("User-Agent", userAgent)
	if u.Token != "" && strings.HasPrefix(url, u.GitHubAPI+"/") {
		req.Header.Set("Authorization", "Bearer "+u.Token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := u.Client.Do(req)
	if err != nil {
		return nil, true, err //nolint:wrapcheck // fetch names the URL
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err = io.ReadAll(resp.Body)
	if resp.StatusCode >= http.StatusBadRequest {
		return nil, retried(resp.StatusCode), fmt.Errorf("%w %d", errStatus, resp.StatusCode)
	}
	if err != nil {
		return nil, true, err //nolint:wrapcheck // fetch names the URL
	}
	return raw, false, nil
}

// fetchJSON is fetch decoding the body into v.
func (u Upstream) fetchJSON(ctx context.Context, url string, payload, v any) error {
	raw, err := u.fetch(ctx, url, payload)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrRunnerImage, url, err)
	}
	return nil
}

// versionKey is version's numeric components, which order versions as
// releases do: 1.10.0 after 1.9.0.
func versionKey(version string) []int {
	parts := strings.Split(version, ".")
	key := make([]int, len(parts))
	for i, p := range parts {
		key[i], _ = strconv.Atoi(p)
	}
	return key
}

// byVersion orders stable versions numerically.
func byVersion(a, b string) int { return slices.Compare(versionKey(a), versionKey(b)) }

// Releases are tool's stable releases published after since, an RFC 3339
// time compared as a string as the services spell it: ansible-core's
// versions on PyPI with a file that is not yanked uploaded after since,
// in version order, and the GitHub releases of the other tools that are
// neither drafts nor prereleases, in the order GitHub lists them. Every
// page of GitHub's releases is read, so a backport published late to an
// older line counts.
func (u Upstream) Releases(ctx context.Context, tool, since string) ([]string, error) {
	u = u.resolved()
	if tool == "ansible" {
		return u.ansibleReleases(ctx, since)
	}
	repo, ok := repositories[tool]
	if !ok {
		return nil, fmt.Errorf("%w: %s is no upstream tool", ErrRunnerImage, tool)
	}
	versions := []string{}
	var cursor *string
	for {
		var doc struct {
			Data struct {
				Repository *struct {
					Releases struct {
						Nodes []struct {
							TagName      string `json:"tagName"`
							IsDraft      bool   `json:"isDraft"`
							IsPrerelease bool   `json:"isPrerelease"`
							PublishedAt  string `json:"publishedAt"`
						} `json:"nodes"`
						PageInfo struct {
							HasNextPage bool    `json:"hasNextPage"`
							EndCursor   *string `json:"endCursor"`
						} `json:"pageInfo"`
					} `json:"releases"`
				} `json:"repository"`
			} `json:"data"`
			Errors json.RawMessage `json:"errors"`
		}
		payload := map[string]any{
			"query":     releasesQuery,
			"variables": map[string]any{"owner": repo[0], "name": repo[1], "after": cursor},
		}
		if err := u.fetchJSON(ctx, u.GitHubAPI+"/graphql", payload, &doc); err != nil {
			return nil, err
		}
		if e := bytes.TrimSpace(doc.Errors); len(e) > 0 && !bytes.Equal(e, []byte("null")) && !bytes.Equal(e, []byte("[]")) {
			return nil, fmt.Errorf("%w: GitHub release discovery failed: %s", ErrRunnerImage, e)
		}
		if doc.Data.Repository == nil {
			return nil, fmt.Errorf("%w: GitHub release discovery failed: no repository %s/%s", ErrRunnerImage, repo[0], repo[1])
		}
		releases := doc.Data.Repository.Releases
		for _, r := range releases.Nodes {
			version := strings.TrimPrefix(r.TagName, "v")
			if stableVersion.MatchString(version) && !r.IsDraft && !r.IsPrerelease && r.PublishedAt > since {
				versions = append(versions, version)
			}
		}
		page := releases.PageInfo
		if !page.HasNextPage {
			return versions, nil
		}
		if equalCursor(page.EndCursor, cursor) {
			return nil, fmt.Errorf("%w: GitHub release pagination made no progress", ErrRunnerImage)
		}
		cursor = page.EndCursor
	}
}

func equalCursor(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// pypiFile is one file of a PyPI release.
type pypiFile struct {
	Yanked     bool   `json:"yanked"`
	UploadTime string `json:"upload_time_iso_8601"` //nolint:tagliatelle // PyPI's spelling
}

// ansibleReleases are ansible-core's stable versions with a file that is
// not yanked uploaded after since, in version order.
func (u Upstream) ansibleReleases(ctx context.Context, since string) ([]string, error) {
	var doc struct {
		Releases map[string][]pypiFile `json:"releases"`
	}
	if err := u.fetchJSON(ctx, u.PyPI+"/pypi/ansible-core/json", nil, &doc); err != nil {
		return nil, err
	}
	versions := []string{}
	for version, files := range doc.Releases {
		if stableVersion.MatchString(version) && slices.ContainsFunc(files, func(f pypiFile) bool {
			return !f.Yanked && f.UploadTime > since
		}) {
			versions = append(versions, version)
		}
	}
	slices.SortFunc(versions, byVersion)
	return versions, nil
}

// Checksums are the SHA-256 sums the tool's release publishes for its
// linux/amd64 and linux/arm64 files, keyed by file name.
func (u Upstream) Checksums(ctx context.Context, tool, version string) (map[string]string, error) {
	u = u.resolved()
	var url string
	var names []string
	switch tool {
	case "terraform":
		url = u.HashiCorp + "/terraform/" + version + "/terraform_" + version + "_SHA256SUMS"
		names = []string{"terraform_" + version + "_linux_amd64.zip", "terraform_" + version + "_linux_arm64.zip"}
	case "opentofu":
		url = u.GitHub + "/opentofu/opentofu/releases/download/v" + version + "/tofu_" + version + "_SHA256SUMS"
		names = []string{"tofu_" + version + "_linux_amd64.zip", "tofu_" + version + "_linux_arm64.zip"}
	case terragrunt:
		url = u.GitHub + "/gruntwork-io/terragrunt/releases/download/v" + version + "/SHA256SUMS"
		names = []string{"terragrunt_linux_amd64", "terragrunt_linux_arm64"}
	case "pulumi":
		url = u.GitHub + "/pulumi/pulumi/releases/download/v" + version + "/pulumi-" + version + "-checksums.txt"
		names = []string{"pulumi-v" + version + "-linux-x64.tar.gz", "pulumi-v" + version + "-linux-arm64.tar.gz"}
	default:
		return nil, fmt.Errorf("%w: %s publishes no checksums the images install from", ErrRunnerImage, tool)
	}
	raw, err := u.fetch(ctx, url, nil)
	if err != nil {
		return nil, err
	}
	sums := map[string]string{}
	for line := range strings.Lines(string(raw)) {
		if fields := strings.Fields(line); len(fields) == 2 {
			sums[strings.TrimLeft(fields[1], "*")] = fields[0]
		}
	}
	selected := make(map[string]string, len(names))
	for _, name := range names {
		sum, ok := sums[name]
		if !ok || !sha256Hex.MatchString(sum) {
			return nil, fmt.Errorf("%w: %s %s: invalid upstream checksum", ErrRunnerImage, tool, version)
		}
		selected[name] = sum
	}
	return selected, nil
}
