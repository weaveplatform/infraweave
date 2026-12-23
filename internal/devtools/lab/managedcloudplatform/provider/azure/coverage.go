package azure

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/coverflush"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// How long FlushCoverage waits for the restarted revision's replicas to
// run again: the startup probe allows five minutes for the migrations and
// the keyring, and each old replica its 45-second grace period first.
const replicasBound = 10 * time.Minute

// grantBound is how long a coverage blob command refused for want of a
// data-plane role is retried: a new role assignment takes up to a minute
// to reach the storage account.
const grantBound = 2 * time.Minute

// runningStates are the states of a revision whose replicas all run; a
// revision whose minimum is its maximum reports the second.
var runningStates = []string{"Running", "RunningAtMaxScale"}

// deniedMarkers are the codes az storage reports for a request the
// caller's roles do not admit yet.
var deniedMarkers = []string{"AuthorizationPermissionMismatch", "AuthorizationFailure", "required permissions"}

var (
	appName       = regexp.MustCompile(`^[a-z][a-z0-9-]{0,30}[a-z0-9]$`)
	accountName   = regexp.MustCompile(`^[a-z0-9]{3,24}$`)
	blobContainer = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)
	revisionName  = regexp.MustCompile(`^[a-z][a-z0-9-]{0,99}$`)
	appIDSuffix   = regexp.MustCompile(`^providers/Microsoft\.App/containerApps/([^/]+)$`)
)

// ErrCoverageDeployment is returned for a deployment whose platform
// output names no container app, storage account or blob
// container.
var ErrCoverageDeployment = errors.New("the azure deployment names no container app, storage account or blob container")

// ErrCoverageRevision is returned for a container app with no single
// active revision to restart.
var ErrCoverageRevision = errors.New("azure: the container app has no single active revision")

// ErrCoverageObject is returned for a blob below the coverage prefix that
// is not <host>/<coverage file>.
var ErrCoverageObject = errors.New("a blob below the coverage prefix is no coverage file of a replica")

// coverageTarget is where a deployment's coverage is: the container app
// by subscription, group and name, and the storage account and blob
// container the replicas upload to.
type coverageTarget struct {
	subscription, group, app, account, container string
}

// serverApp is the group and name of the server's container app, which the
// platform output names: the inventory lists every app of the
// environment, Dex's among them. Both are empty when it names none in the
// deployment's subscription.
func serverApp(d provider.Deployment) (group, app string) {
	var platform struct {
		Service string `json:"service"`
	}
	if json.Unmarshal(d.Platform, &platform) != nil {
		return "", ""
	}
	parts := resourceID.FindStringSubmatch(platform.Service)
	if parts == nil || !strings.EqualFold(parts[1], d.Identifiers[SubscriptionKey]) {
		return "", ""
	}
	m := appIDSuffix.FindStringSubmatch(platform.Service[len(parts[0]):])
	if m == nil {
		return "", ""
	}
	return parts[2], m[1]
}

func coverageTargetOf(d provider.Deployment) (coverageTarget, error) {
	var platform struct {
		Storage struct {
			AccountURL string `json:"account_url"` //nolint:tagliatelle // the Terraform output's key
			Container  string `json:"container"`
		} `json:"storage"`
	}
	if err := json.Unmarshal(d.Platform, &platform); err != nil {
		return coverageTarget{}, fmt.Errorf("%w: the platform output: %w", ErrCoverageDeployment, err)
	}
	t := coverageTarget{subscription: d.Identifiers[SubscriptionKey], container: platform.Storage.Container}
	if u, err := url.Parse(platform.Storage.AccountURL); err == nil && u.Scheme == "https" {
		t.account, _, _ = strings.Cut(u.Hostname(), ".")
	}
	t.group, t.app = serverApp(d)
	if !uuid.MatchString(t.subscription) || !group.MatchString(t.group) || !appName.MatchString(t.app) ||
		!accountName.MatchString(t.account) || !blobContainer.MatchString(t.container) {
		return coverageTarget{}, ErrCoverageDeployment
	}
	return t, nil
}

// appArgs are the arguments that name the container app.
func (t coverageTarget) appArgs() []string {
	return []string{"--name", t.app, "--resource-group", t.group, "--subscription", t.subscription}
}

// revision is a container app revision as az lists it.
type revision struct {
	Name       string `json:"name"`
	Properties struct {
		Active       bool   `json:"active"`
		Replicas     int    `json:"replicas"`
		RunningState string `json:"runningState"`
		Template     struct {
			Scale struct {
				MinReplicas int `json:"minReplicas"`
			} `json:"scale"`
		} `json:"template"`
	} `json:"properties"`
}

// replica is a revision's replica as az lists it.
type replica struct {
	Name       string `json:"name"`
	Properties struct {
		CreatedTime  string `json:"createdTime"`
		RunningState string `json:"runningState"`
	} `json:"properties"`
}

// FlushCoverage restarts the container app's active revision: Container
// Apps stops every replica, each server writes its counters as it exits
// and the replica's coverage sidecar uploads them. It then waits until the
// revision reports its minimum of replicas running and every replica it
// lists started after the restart, so the platform answers again. A zero
// Deployment is wired: it returns nil without reaching the cloud.
func (p *Provider) FlushCoverage(ctx context.Context, d provider.Deployment) error {
	if d.IsZero() {
		return nil
	}
	t, err := coverageTargetOf(d)
	if err != nil {
		return err
	}
	var revisions []revision
	if err := p.containerApp(ctx, &revisions, t, "revision", "list"); err != nil {
		return err
	}
	var active []revision
	for _, r := range revisions {
		if r.Properties.Active {
			active = append(active, r)
		}
	}
	if len(active) != 1 || !revisionName.MatchString(active[0].Name) || active[0].Properties.Template.Scale.MinReplicas < 1 {
		return ErrCoverageRevision
	}
	rev := active[0]
	var before []replica
	if err := p.containerApp(ctx, &before, t, "replica", "list", "--revision", rev.Name); err != nil {
		return err
	}
	if _, _, err := p.cli(p.Redactor).Run(ctx, "az", slices.Concat([]string{"containerapp", "revision", "restart"},
		t.appArgs(), []string{"--revision", rev.Name, "--output", "none"})...); err != nil {
		return fmt.Errorf("azure: %w", unavailable(err))
	}
	if err := p.replicasRunning(ctx, t, rev, before); err != nil {
		return fmt.Errorf("azure: the revision after a flush: %w", err)
	}
	return nil
}

// containerApp runs az containerapp with the verbs, the app's arguments
// and args, and decodes its JSON answer into v.
func (p *Provider) containerApp(ctx context.Context, v any, t coverageTarget, verb1, verb2 string, args ...string) error {
	return p.readJSON(ctx, v, "az", slices.Concat([]string{"containerapp", verb1, verb2}, t.appArgs(), args, []string{"--output", "json"})...)
}

// replicasRunning waits until rev reports a running state and its minimum
// of replicas, and lists exactly that many replicas, each running and none
// one of before: a replica that keeps its name counts only once it was
// created again.
func (p *Provider) replicasRunning(ctx context.Context, t coverageTarget, rev revision, before []replica) error {
	ctx, cancel := context.WithTimeout(ctx, replicasBound)
	defer cancel()
	old := make(map[string]string, len(before))
	for _, r := range before {
		old[r.Name] = r.Properties.CreatedTime
	}
	want := rev.Properties.Template.Scale.MinReplicas
	return p.until(ctx, func() (bool, error) {
		var shown revision
		if err := p.containerApp(ctx, &shown, t, "revision", "show", "--revision", rev.Name); err != nil {
			return false, err
		}
		if !slices.Contains(runningStates, shown.Properties.RunningState) || shown.Properties.Replicas != want {
			return false, nil
		}
		var listed []replica
		if err := p.containerApp(ctx, &listed, t, "replica", "list", "--revision", rev.Name); err != nil {
			return false, err
		}
		if len(listed) != want {
			return false, nil
		}
		for _, r := range listed {
			created, seen := old[r.Name]
			if r.Properties.RunningState != "Running" || (seen && created == r.Properties.CreatedTime) {
				return false, nil
			}
		}
		return true, nil
	})
}

// until runs check every poll interval until it reports done, fails, or
// ctx ends.
func (p *Provider) until(ctx context.Context, check func() (bool, error)) error {
	for {
		done, err := check()
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", provider.ErrUnavailable, ctx.Err())
		case <-time.After(p.poll()):
		}
	}
}

func (p *Provider) poll() time.Duration {
	if p.PollInterval > 0 {
		return p.PollInterval
	}
	return PollInterval
}

// FetchCoverage downloads every blob below provider.CoveragePrefix in the
// deployment's container, coverage/<replica host name>/<file>, to
// dir/<replica host name>/<file>, and deletes each once it is written,
// signed in as the caller: the role the hosting root grants whoever
// applies it. A command the storage account refuses for want of that role
// is retried for grantBound, since a new assignment reaches the data plane
// late. It refuses a blob that is not a coverage file of one host.
func (p *Provider) FetchCoverage(ctx context.Context, d provider.Deployment, dir string) error {
	t, err := coverageTargetOf(d)
	if err != nil {
		return err
	}
	deadline := p.now().Add(grantBound)
	blob := func(verb string, args ...string) ([]byte, error) {
		return p.storage(ctx, deadline, append([]string{
			"storage", "blob", verb, "--account-name", t.account,
			"--container-name", t.container, "--auth-mode", "login",
		}, args...)...)
	}
	out, err := blob("list", "--prefix", provider.CoveragePrefix+"/", "--num-results", "*", "--output", "json")
	if err != nil {
		return err
	}
	var listed []struct {
		Name string `json:"name"`
	}
	if len(strings.TrimSpace(string(out))) > 0 {
		if err := json.Unmarshal(out, &listed); err != nil {
			return fmt.Errorf("%w: az storage blob list answered malformed JSON", provider.ErrUnavailable)
		}
	}
	for _, b := range listed {
		host, name, ok := strings.Cut(strings.TrimPrefix(b.Name, provider.CoveragePrefix+"/"), "/")
		if !strings.HasPrefix(b.Name, provider.CoveragePrefix+"/") || !ok || host == "" || host == "." || host == ".." ||
			strings.ContainsAny(host, `\`) || !coverflush.CoverageFile(name) {
			return ErrCoverageObject
		}
		if err := os.MkdirAll(filepath.Join(dir, host), 0o750); err != nil {
			return fmt.Errorf("azure: coverage: %w", err)
		}
		if _, err := blob("download", "--name", b.Name, "--file", filepath.Join(dir, host, name), "--output", "none"); err != nil {
			return err
		}
		if _, err := blob("delete", "--name", b.Name, "--output", "none"); err != nil {
			return err
		}
	}
	return nil
}

// storage runs one az storage command, again every poll interval while the
// account refuses it for want of a role and deadline has not passed.
func (p *Provider) storage(ctx context.Context, deadline time.Time, args ...string) ([]byte, error) {
	for {
		out, stderr, err := p.cli(p.Redactor).Run(ctx, "az", args...)
		if err == nil {
			return out, nil
		}
		if !errors.Is(err, command.ErrExit) || !containsAny(stderr, deniedMarkers) || !p.now().Before(deadline) {
			return nil, fmt.Errorf("azure: %w", unavailable(err))
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("azure: %w", unavailable(err))
		case <-time.After(p.poll()):
		}
	}
}
