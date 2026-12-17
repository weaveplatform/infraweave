package managedcloudplatform

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/github"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

// KindGitHubRepository is the inventory kind of a repository in the run's
// GitHub organization, whose ID is <organization>/<name>.
const KindGitHubRepository = "github:repository"

// External reads back one kind of resource a run owns that no cloud
// provider can see. Present answers whether the resource id names
// exists; an error is an answer that could not be read.
type External interface {
	Kind() string
	Present(ctx context.Context, id string) (bool, error)
}

// ErrExternal is returned for a resource outside the clouds that a
// readback could not read as absent.
var ErrExternal = errors.New("a resource outside the clouds")

// externals are the Platform's readers outside the clouds: Externals, or
// when it is nil the GitHub repository reader with the credential the
// run's source repository is created with.
func (p *Platform) externals() []External {
	if p.Externals != nil {
		return p.Externals
	}
	return []External{githubRepository{getenv: p.getenv(), client: &http.Client{Timeout: discoveryRequestBound}}}
}

// githubRepository reads a repository of the run's GitHub organization by its
// <organization>/<name> through GitHub's REST API, with the organization
// administrator's token.
type githubRepository struct {
	getenv func(string) string
	client *http.Client
	// api is the REST API's base URL; empty is GitHub's.
	api string
}

func (githubRepository) Kind() string { return KindGitHubRepository }

func (g githubRepository) Present(ctx context.Context, id string) (bool, error) {
	token := g.getenv(github.EnvAdminToken)
	if token == "" {
		return false, fmt.Errorf("%w: %s is not set", ErrExternal, github.EnvAdminToken)
	}
	organization, name, ok := strings.Cut(id, "/")
	if !ok || organization == "" || name == "" || strings.Contains(name, "/") {
		return false, fmt.Errorf("%w: %q is not <organization>/<name>", ErrExternal, id)
	}
	api := g.api
	if api == "" {
		api = github.API
	}
	h := hostedvcsproviders.Host{Getenv: g.getenv, Client: g.client, Wait: sleepUntil}
	found, err := hostedvcsproviders.Exists(ctx, h, api+"/repos/"+url.PathEscape(organization)+"/"+url.PathEscape(name), hostedvcsproviders.Bearer(token))
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrExternal, err)
	}
	return found, nil
}

// namespace is a kind's namespace, what precedes its first colon.
func namespace(kind string) string {
	n, _, _ := strings.Cut(kind, ":")
	return n
}

// outside reports whether kind is read outside the clouds: its namespace
// is that of an External's kind. A cloud's readback leaves such entries
// out.
func (t *teardown) outside(kind string) bool {
	return slices.ContainsFunc(slices.Collect(maps.Keys(t.externals)), func(k string) bool { return namespace(k) == namespace(kind) })
}

// key is how the teardown tells one resource outside the clouds from
// another: GitHub compares names case-insensitively.
func key(kind, id string) string { return kind + "\x00" + strings.ToLower(id) }

// seenPresent returns the check a stage of cloud passes before it is
// destroyed: every owned entry cloud journals of a kind an External
// reads must answer present. A credential that cannot see a private
// repository is told it is absent, as if it were gone, so an entry this
// process never saw present is unknown, and its stage is not destroyed.
func (t *teardown) seenPresent(cloud string) func(context.Context) error {
	return func(ctx context.Context) error {
		var errs []error
		for _, e := range entries(t.d.Clouds[cloud]) {
			x, ok := t.externals[e.Kind]
			if !e.Owned || !ok {
				continue
			}
			found, err := x.Present(ctx, e.ID)
			if err == nil && !found {
				err = fmt.Errorf("%w: %s %s was never seen present before its stage's destroy", ErrExternal, e.Kind, e.ID)
			}
			if err != nil {
				t.mu.Lock()
				t.refused[key(e.Kind, e.ID)] = t.e.Redactor.Scrub(err.Error())
				t.mu.Unlock()
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}
}

// external is one resource a readback outside the clouds reads.
type external struct {
	record journal.External
	reader External
}

// readExternals reads back what the run owns outside the clouds, every
// ReadbackInterval until each is absent or the deadline passes: every
// owned entry the journal holds of a kind an External reads, and the
// run's source repository by its name, whether or not a stage journalled
// it. An owned entry of an outside kind no External reads, an answer
// that could not be read and an entry never seen present before its
// destroy are unknown; unknown and present fail the cleanup.
func (t *teardown) readExternals(ctx context.Context) ([]journal.External, error) {
	var list []*external
	seen := map[string]bool{}
	add := func(kind, id string) *external {
		k := key(kind, id)
		if seen[k] {
			return nil
		}
		seen[k] = true
		x := &external{record: journal.External{Kind: kind, ID: id}, reader: t.externals[kind]}
		list = append(list, x)
		return x
	}
	for _, cloud := range slices.Sorted(maps.Keys(t.d.Clouds)) {
		for _, e := range entries(t.d.Clouds[cloud]) {
			if !e.Owned || !t.outside(e.Kind) && t.readByProvider(cloud) {
				continue
			}
			add(e.Kind, e.ID)
		}
	}
	name := journal.SourcesRepository(t.owner)
	if organization := t.p.getenv()(github.EnvOrganization); organization == "" {
		if x := add(KindGitHubRepository, name); x != nil {
			x.record.Outcome, x.record.Error = Unknown, github.EnvOrganization+" is not set"
		}
	} else {
		add(KindGitHubRepository, organization+"/"+name)
	}
	t.mu.Lock()
	for _, x := range list {
		if x.record.Outcome != "" {
			continue
		}
		if why, ok := t.refused[key(x.record.Kind, x.record.ID)]; ok {
			x.record.Outcome, x.record.Error = Unknown, why
		} else if x.reader == nil {
			x.record.Outcome, x.record.Error = Unknown, "nothing reads kind "+x.record.Kind
		}
	}
	t.mu.Unlock()
	t.poll(ctx, list)
	out := make([]journal.External, 0, len(list))
	var errs []error
	for _, x := range list {
		out = append(out, x.record)
		if x.record.Outcome != Absent {
			errs = append(errs, fmt.Errorf("%w: %s %s is %s%s", ErrExternal, x.record.Kind, x.record.ID, x.record.Outcome, suffix(x.record.Error)))
		}
	}
	return out, errors.Join(errs...)
}

// readByProvider reports whether cloud's own provider reads what cloud
// journals.
func (t *teardown) readByProvider(cloud string) bool {
	_, err := t.p.providers().Lookup(cloud)
	return err == nil
}

// poll reads every resource of list that has no outcome yet until it is
// absent, its answer cannot be read or the deadline passes, which leaves
// it present.
func (t *teardown) poll(ctx context.Context, list []*external) {
	for {
		present := 0
		for _, x := range list {
			if x.record.Outcome != "" && x.record.Outcome != Present {
				continue
			}
			found, err := x.reader.Present(ctx, x.record.ID)
			switch {
			case err != nil:
				x.record.Outcome, x.record.Error = Unknown, t.e.Redactor.Scrub(err.Error())
			case found:
				x.record.Outcome = Present
				present++
			default:
				x.record.Outcome = Absent
			}
		}
		if present == 0 || !time.Now().Before(t.deadline) {
			return
		}
		t.line("external", fmt.Sprintf("readback: %d still present; reading again in %s", present, ReadbackInterval))
		if err := sleepUntil(ctx, min(ReadbackInterval, time.Until(t.deadline))); err != nil {
			for _, x := range list {
				if x.record.Outcome == Present {
					x.record.Outcome, x.record.Error = Unknown, err.Error()
				}
			}
			return
		}
	}
}

func suffix(message string) string {
	if message == "" {
		return ""
	}
	return ": " + message
}

// keepIdentityProvider holds the identity provider the run of owner
// started, which its teardown stops.
func (p *Platform) keepIdentityProvider(owner string, idp *IdentityProvider) {
	p.running.Store(owner, idp)
}

// takeIdentityProvider returns and forgets the identity provider this
// process started for owner, nil when it started none.
func (p *Platform) takeIdentityProvider(owner string) *IdentityProvider {
	v, ok := p.running.LoadAndDelete(owner)
	if !ok {
		return nil
	}
	return v.(*IdentityProvider) //nolint:forcetypeassert // only keepIdentityProvider stores
}
