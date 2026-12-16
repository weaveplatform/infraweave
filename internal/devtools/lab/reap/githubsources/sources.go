package githubsources

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/github"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap"
)

const (
	// Name names the sweeper in the report.
	Name = "github-run-sources"
	// Kind is the kind of each leftover.
	Kind = "github:repository"
	// API is GitHub's REST API.
	API = "https://api.github.com"
	// pageSize is how many repositories one page lists, GitHub's most.
	pageSize = 100
	// requestBound bounds one API call.
	requestBound = 30 * time.Second
)

var (
	// ErrNotARunRepository is returned by Delete and Present for a
	// repository that is not the source repository of the leftover's
	// owner in the organization.
	ErrNotARunRepository = errors.New("not a run's source repository")
	// ErrUnset is returned by New for a variable that is unset.
	ErrUnset = errors.New("a variable is unset")
)

// Sweeper is the reap.Sweeper of the test organization's run source
// repositories.
type Sweeper struct {
	organization string
	token        string
	api          string
	// Client reaches the API; New sets one.
	Client *http.Client
	// Wait waits between a failed call's attempts; New sets a timer.
	Wait func(ctx context.Context, d time.Duration) error
}

var _ reap.Sweeper = (*Sweeper)(nil)

// New reads the organization and the administrator's token through getenv.
// api empty is GitHub's.
func New(getenv func(string) string, api string) (*Sweeper, error) {
	organization, token := getenv(github.EnvOrganization), getenv(github.EnvAdminToken)
	switch {
	case organization == "":
		return nil, fmt.Errorf("%w: %s", ErrUnset, github.EnvOrganization)
	case token == "":
		return nil, fmt.Errorf("%w: %s", ErrUnset, github.EnvAdminToken)
	}
	if api == "" {
		api = API
	}
	return &Sweeper{
		organization: organization, token: token, api: strings.TrimSuffix(api, "/"),
		Client: &http.Client{Timeout: requestBound}, Wait: wait,
	}, nil
}

func wait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("wait: %w", context.Cause(ctx))
	case <-t.C:
		return nil
	}
}

// Name is Name.
func (*Sweeper) Name() string { return Name }

func (s *Sweeper) host() hostedvcsproviders.Host {
	return hostedvcsproviders.Host{Client: s.Client, Wait: s.Wait, Now: time.Now, Getenv: func(string) string { return "" }}
}

func (s *Sweeper) authorize() func(*http.Request) { return hostedvcsproviders.Bearer(s.token) }

func (s *Sweeper) repository(name string) string {
	return s.api + "/repos/" + url.PathEscape(s.organization) + "/" + url.PathEscape(name)
}

// Leftovers lists the organization's repositories named for a run, oldest
// first. A page that cannot be read fails the listing.
func (s *Sweeper) Leftovers(ctx context.Context) ([]reap.Leftover, error) {
	var out []reap.Leftover
	for page := 1; ; page++ {
		var repos []struct {
			Name      string    `json:"name"`
			CreatedAt time.Time `json:"created_at"` //nolint:tagliatelle // GitHub's field name
		}
		r := hostedvcsproviders.Request{
			Method: http.MethodGet, Authorize: s.authorize(), Decode: &repos,
			URL: s.api + "/orgs/" + url.PathEscape(s.organization) + "/repos?type=all&sort=created&direction=asc&per_page=" +
				strconv.Itoa(pageSize) + "&page=" + strconv.Itoa(page),
		}
		status, err := hostedvcsproviders.Call(ctx, s.host(), r)
		if err == nil {
			err = hostedvcsproviders.Expect(r, status, http.StatusOK)
		}
		if err != nil {
			return nil, fmt.Errorf("list the organization's repositories: %w", err)
		}
		for _, repo := range repos {
			if owner, ok := journal.SourcesOwner(repo.Name); ok {
				out = append(out, reap.Leftover{Kind: Kind, ID: s.organization + "/" + repo.Name, Owner: owner, CreatedAt: repo.CreatedAt})
			}
		}
		if len(repos) < pageSize {
			return out, nil
		}
	}
}

// name is the repository name l names, once its ID is the organization's
// and its name is the source repository of l's owner. Nothing else is
// ever deleted or read back, whatever the token could reach.
func (s *Sweeper) name(l reap.Leftover) (string, error) {
	organization, name, ok := strings.Cut(l.ID, "/")
	if !ok || organization != s.organization || l.Kind != Kind {
		return "", fmt.Errorf("%w: %s", ErrNotARunRepository, l.ID)
	}
	if owner, ok := journal.SourcesOwner(name); !ok || owner != l.Owner {
		return "", fmt.Errorf("%w: %s", ErrNotARunRepository, l.ID)
	}
	return name, nil
}

// Delete deletes l's repository; one already gone is success.
func (s *Sweeper) Delete(ctx context.Context, l reap.Leftover) error {
	name, err := s.name(l)
	if err != nil {
		return err
	}
	if err := hostedvcsproviders.Delete(ctx, s.host(), s.repository(name), s.authorize()); err != nil {
		return fmt.Errorf("delete %s: %w", l.ID, err)
	}
	return nil
}

// Present reports whether l's repository exists: 200 is present, 404 is
// absent and any other answer is an error.
func (s *Sweeper) Present(ctx context.Context, l reap.Leftover) (bool, error) {
	name, err := s.name(l)
	if err != nil {
		return false, err
	}
	found, err := hostedvcsproviders.Exists(ctx, s.host(), s.repository(name), s.authorize())
	if err != nil {
		return false, fmt.Errorf("read %s: %w", l.ID, err)
	}
	return found, nil
}
