package hosted

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type repository struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Slug string `json:"slug"`
}

// Repositories visits the lab's configured organization or project. API
// credentials are confined to requests to the configured HTTPS origin.
type Repositories struct {
	list, remove, purge *url.URL
	user, token         string
	decode              func(*http.Response) ([]repository, string, error)
}

// GitHubRepos reads and removes repositories of one GitHub organization.
func GitHubRepos(organization, token string) *Repositories {
	base := &url.URL{Scheme: "https", Host: "api.github.com"}
	list := base.JoinPath("orgs", organization, "repos")
	list.RawQuery = "type=all&per_page=100&sort=created&direction=asc"
	return &Repositories{
		list: list, remove: base.JoinPath("repos", organization), token: token,
		decode: func(response *http.Response) ([]repository, string, error) {
			var items []struct {
				Name string `json:"name"`
			}
			err := json.NewDecoder(response.Body).Decode(&items)
			repos := make([]repository, 0, len(items))
			for _, item := range items {
				repos = append(repos, repository{ID: item.Name, Name: item.Name})
			}
			var next string
			for _, link := range strings.Split(response.Header.Get("Link"), ",") {
				target, rel, ok := strings.Cut(strings.TrimSpace(link), ">;")
				if ok && strings.TrimSpace(rel) == `rel="next"` {
					next = strings.TrimPrefix(target, "<")
				}
			}
			return repos, next, err
		},
	}
}

// BitbucketRepos reads and removes repositories of one Bitbucket workspace.
func BitbucketRepos(workspace, project, user, token string) *Repositories {
	base := &url.URL{Scheme: "https", Host: "api.bitbucket.org"}
	remove := base.JoinPath("2.0", "repositories", workspace)
	list := *remove
	list.RawQuery = url.Values{"pagelen": {"100"}, "q": {fmt.Sprintf(`name~"infraweave-lab-" AND project.key=%q`, project)}}.Encode()
	return &Repositories{
		list: &list, remove: remove, user: user, token: token,
		decode: func(response *http.Response) ([]repository, string, error) {
			var page struct {
				Values []repository `json:"values"`
				Next   string       `json:"next"`
			}
			err := json.NewDecoder(response.Body).Decode(&page)
			for i := range page.Values {
				page.Values[i].ID = page.Values[i].Slug
			}
			return page.Values, page.Next, err
		},
	}
}

// AzureRepos reads and removes repositories of one Azure DevOps project.
func AzureRepos(organization, project, token string) (*Repositories, error) {
	base, err := url.Parse(organization)
	if err != nil || base.Scheme != "https" || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, fmt.Errorf("Azure DevOps organization URL must be HTTPS without credentials, query or fragment")
	}
	git := base.JoinPath(project, "_apis", "git")
	remove := git.JoinPath("repositories")
	list := *remove
	list.RawQuery = "api-version=7.1"
	return &Repositories{
		list: &list, remove: remove, purge: git.JoinPath("recycleBin", "repositories"), user: "pat", token: token,
		decode: func(response *http.Response) ([]repository, string, error) {
			var page struct {
				Value []repository `json:"value"`
			}
			err := json.NewDecoder(response.Body).Decode(&page)
			return page.Value, "", err
		},
	}, nil
}

func (r *Repositories) request(ctx context.Context, method string, endpoint *url.URL) (*http.Response, error) {
	if endpoint.Scheme != r.list.Scheme || endpoint.Host != r.list.Host || endpoint.User != nil {
		return nil, fmt.Errorf("VCS repositories API returned a different origin")
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("construct VCS repositories request")
	}
	if r.user == "" {
		req.Header.Set("Authorization", "Bearer "+r.token)
	} else {
		req.SetBasicAuth(r.user, r.token)
	}
	req.Header.Set("Accept", "application/json")
	client := http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	response, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s VCS repositories API request failed", method)
	}
	return response, nil
}

func (r *Repositories) read(ctx context.Context, start *url.URL) ([]repository, error) {
	var repos []repository
	for page, endpoint := 0, start; endpoint != nil; page++ {
		if page >= 100 {
			return nil, fmt.Errorf("VCS repositories API exceeded 100 pages")
		}
		response, err := r.request(ctx, http.MethodGet, endpoint)
		if err != nil {
			return nil, err
		}
		if response.StatusCode != http.StatusOK {
			_ = response.Body.Close()
			return nil, fmt.Errorf("list VCS repositories: HTTP %d", response.StatusCode)
		}
		items, next, err := r.decode(response)
		_ = response.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("decode VCS repositories response")
		}
		repos = append(repos, items...)
		if next == "" {
			break
		}
		endpoint, err = url.Parse(next)
		if err != nil {
			return nil, fmt.Errorf("invalid VCS repositories next page")
		}
	}
	return repos, nil
}

func (r *Repositories) delete(ctx context.Context, base *url.URL, id string) error {
	if id == "" || id == "." || id == ".." || strings.ContainsAny(id, "/\\") {
		return fmt.Errorf("VCS repositories API returned an invalid repository identifier")
	}
	endpoint := base.JoinPath(id)
	if r.purge != nil {
		endpoint.RawQuery = "api-version=7.1"
	}
	response, err := r.request(ctx, http.MethodDelete, endpoint)
	if err != nil {
		return err
	}
	defer func() { _ = response.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	if response.StatusCode != http.StatusNoContent && response.StatusCode != http.StatusNotFound && response.StatusCode != http.StatusOK {
		return fmt.Errorf("delete VCS repository: HTTP %d", response.StatusCode)
	}
	return nil
}

// Include names from the former workflow, which used the decimal run ID.
var labName = regexp.MustCompile(`^infraweave-lab-([0-9]+)-(?:[0-9a-f]{32}|[0-9]+)(?:-other)?$`)

func stale(name string, now time.Time) bool {
	match := labName.FindStringSubmatch(name)
	if match == nil {
		return false
	}
	seconds, err := strconv.ParseInt(match[1], 10, 64)
	return err == nil && seconds > 0 && time.Unix(seconds, 0).Before(now.Add(-24*time.Hour))
}

// Sweep deletes only lab-owned repository names older than one day.
func (r *Repositories) Sweep(ctx context.Context, now time.Time) error {
	repos, err := r.read(ctx, r.list)
	if err != nil {
		return err
	}
	for _, repo := range repos {
		if !stale(repo.Name, now) {
			continue
		}
		if err := r.delete(ctx, r.remove, repo.ID); err != nil {
			return err
		}
	}
	if r.purge != nil {
		if err := r.purgeMatching(ctx, func(name string) bool { return stale(name, now) }); err != nil {
			return err
		}
	}
	return nil
}

// VerifyRemoved reads both owned names back after Terraform destroys them.
func (r *Repositories) VerifyRemoved(ctx context.Context, names [2]string) error {
	matches := func(name string) bool { return name == names[0] || name == names[1] }
	repos, err := r.read(ctx, r.list)
	if err != nil {
		return err
	}
	for _, repo := range repos {
		if matches(repo.Name) {
			return fmt.Errorf("an owned VCS repository remains after Terraform destroy")
		}
	}
	if r.purge != nil {
		return r.purgeMatching(ctx, matches)
	}
	return nil
}

func (r *Repositories) purgeMatching(ctx context.Context, match func(string) bool) error {
	endpoint := *r.purge
	endpoint.RawQuery = "api-version=7.1"
	recycled, err := r.read(ctx, &endpoint)
	if err != nil {
		return err
	}
	for _, repo := range recycled {
		if match(repo.Name) {
			if err := r.delete(ctx, r.purge, repo.ID); err != nil {
				return err
			}
		}
	}
	remaining, err := r.read(ctx, &endpoint)
	if err != nil {
		return err
	}
	for _, repo := range remaining {
		if match(repo.Name) {
			return fmt.Errorf("an owned VCS repository remains in the Azure DevOps recycle bin")
		}
	}
	return nil
}
