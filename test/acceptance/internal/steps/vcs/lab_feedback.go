package vcs

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"
	messages "github.com/cucumber/messages/go/v34"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	sourcelab "github.com/weaveplatform/infraweave/internal/vcs/labrepo"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
	lab "github.com/weaveplatform/infraweave/test/lab/vcslive"
)

type liveLabSteps struct {
	w                                                     *harness.World
	ingress                                               *lab.Ingress
	native                                                *lab.Native
	lease                                                 *githubapp.HookLease
	hooks                                                 *lab.TerraformHooks
	vcs                                                   *deployment.VCS
	secret                                                crypt.Value
	provider, integration, stack, branch, tracked, public string
	// slug is the live stack's ID as the API names it; stack is its own ID,
	// which a native check carries and only the database serves.
	slug    string
	request int
	pending map[string]string
	// holds is whether the scenario observes a native check pending before
	// its worker reports, so that each push holds the worker's reports
	// until that step releases them.
	holds bool
	// appHooks reaches the GitHub App's webhook configuration;
	// githubapp.NewAppHooks when nil.
	appHooks func(appID string, privateKey []byte) (githubapp.AppHooks, error)
	// commentMarker and commentCreated are the ordinary comment the scenario
	// posted and the time the provider stamped on it.
	commentMarker  string
	commentCreated time.Time
}

// pendingCheckStep holds the worker back until the check reads pending,
// which a deployed target's worker is not the scenario's to do.
const pendingCheckStep = `^the live native check for run "(\w+)" is pending before its worker reports$`

var pendingCheck = regexp.MustCompile(pendingCheckStep)

func (s *liveLabSteps) register(sc *godog.ScenarioContext) {
	s.pending = map[string]string{}
	sc.Before(s.before)
	sc.After(s.after)
	sc.Step(`^a live "(github|gitlab|bitbucket-cloud|bitbucket-data-center|azure-devops)" lab integration and stack with plan comments "(enabled|disabled)"$`, s.setup)
	sc.Step(`^the live lab pushes a "(TRACKED|PROPOSED)" commit$`, s.push)
	sc.Step(`^the live signed push creates exactly one "(TRACKED|PROPOSED)" run kept as "(\w+)"$`, s.run)
	harness.ProcessOnly(sc, pendingCheckStep, s.pendingCheck)
	// The check is read once the event sink and the report jobs have
	// settled, whose progress only the database serves.
	harness.ProcessOnly(sc, `^the live native check for run "(\w+)" reaches success in its original resource$`, s.successCheck)
	// The runs are counted once the delivery jobs have finished, whose
	// state only the database serves.
	harness.ProcessOnly(sc, `^the live lab opens its pull request without another run$`, s.open)
	sc.Step(`^the live request has the current pushed head before planning completes$`, s.requestHead)
	sc.Step(`^the live request has exactly one native plan comment for run "(\w+)"$`, s.planComment)
	sc.Step(`^the live request keeps both runs "(\w+)" and "(\w+)" with its earlier GitHub plan minimized$`, s.previousComment)
	// The API returns no delivery's stored body or signature, which find
	// the comment's delivery and prove its signed bytes, nor the delivery
	// jobs' state.
	harness.ProcessOnly(sc, `^an ordinary live pull request comment is stored and starts no run$`, s.ordinaryComment)
	s.registerPolicies(sc)
}

// before readies the scenario's lab. On the process target the ingress
// listens on the manifest's webhook listen address and forwards the
// provider's webhooks to the scenario's servers. A deployed target's
// manifest names no listen address: the provider delivers to the deployed
// server's own public URL, which the vcs section's public URL must be.
func (s *liveLabSteps) before(ctx context.Context, sc *godog.Scenario) (context.Context, error) {
	if !slices.Contains(s.w.Tags, "@vcs-provider-integration") {
		return ctx, nil
	}
	s.holds = sc != nil && slices.ContainsFunc(sc.Steps, func(step *messages.PickleStep) bool { return pendingCheck.MatchString(step.Text) })
	vcs, err := s.w.Suite.Deployment.DeployedVCS()
	if err != nil {
		return ctx, err //nolint:wrapcheck // names the manifest's section
	}
	s.vcs, s.public = vcs, vcs.PublicURL
	if vcs.WebhookListen == "" {
		platform, err := s.w.Suite.Deployment.DeployedPlatform()
		if err != nil {
			return ctx, err //nolint:wrapcheck // names the manifest's section
		}
		if strings.TrimRight(platform.PublicURL, "/") != strings.TrimRight(vcs.PublicURL, "/") {
			return ctx, fmt.Errorf("%w: deployment manifest vcs: with no webhook listen address the public URL is the deployed server's", harness.ErrStep)
		}
		return ctx, nil
	}
	in, err := lab.StartIngress(ctx, vcs.WebhookListen)
	if err != nil {
		return ctx, err
	}
	s.ingress = in
	s.w.Settings["server"] = map[string]any{"listen": "127.0.0.1:0", "admin_listen": "127.0.0.1:0", "public_url": s.public, "shutdown": map[string]any{"ready_delay": "0s"}}
	return ctx, nil
}

// workers readies the pool the live stack runs on. On the process target
// it is the pool whose launcher the scenario started, behind the relay
// that holds its reports, and the ingress forwards to server A. On a
// deployed target it is attached pool 1 of the first worker pool cloud
// the manifest's workers section names, which {pool} expands to as the
// step `the worker pool "pool" is attached pool 1 on the worker pool cloud`
// keeps it.
func (s *liveLabSteps) workers() error {
	if s.vcs == nil {
		return fmt.Errorf("%w: live lab requires the deployment manifest's vcs section", harness.ErrStep)
	}
	if s.vcs.WebhookListen != "" {
		if s.ingress == nil || s.w.Relay == nil {
			return fmt.Errorf("%w: live lab requires its ingress and genuine launcher", harness.ErrStep)
		}
		return s.ingress.Attach(s.w.Base("A"))
	}
	hosting, err := s.w.Suite.Deployment.WorkerHosting()
	if err != nil {
		return fmt.Errorf("%w: a deployed target's live lab runs on an attached worker pool: %w", harness.ErrStep, err)
	}
	s.w.IDs["pool"], s.w.IDs["pool.kubeconfig"] = hosting[0].Pools[0], hosting[0].Kubeconfig
	return nil
}

// setup creates the live integration and stack. Their names carry
// {prefix} and they live in {space}; the integration is the account's
// default only in its top space, where a default lives, so a deployed
// target's run space holds a further one.
func (s *liveLabSteps) setup(ctx context.Context, provider, comments string) error {
	if err := s.workers(); err != nil {
		return err
	}
	l, err := sourcelab.FromEnv(sourcelab.EnvNamespace, sourcelab.EnvRepository, sourcelab.EnvToken)
	if err != nil {
		return err
	}
	s.provider = provider
	prefix, space := s.w.IDs[harness.PrefixID], s.w.IDs[harness.SpaceID]
	body := map[string]any{"customInput": map[string]any{
		"name": prefix + "Live lab", "spaceID": space, "isDefault": space == s.w.IDs[harness.TopID], "vcsChecks": "INDIVIDUAL",
	}}
	path, kind := "", ""
	var key githubapp.AppKey
	switch provider {
	case "github":
		key, err = githubapp.DeriveAppKey(l.User, []byte(l.Token))
		if err != nil {
			return err
		}
		path, kind = "/api/v1/github-enterprise-integrations", "GITHUB"
		body["apiHost"], body["appID"], body["privateKey"], body["webhookSecret"] = "https://api.github.com", l.User, l.Token, key.Secret()
		body["userFacingHost"] = "https://github.com"
	case "gitlab":
		path, kind = "/api/v1/gitlab-integrations", "GITLAB"
		body["apiHost"], body["privateToken"] = l.Host, l.Token
	case "bitbucket-cloud":
		path, kind = "/api/v1/bitbucket-cloud-integrations", "BITBUCKET_CLOUD"
		body["email"], body["apiToken"] = l.User, l.Token
	case "bitbucket-data-center":
		path, kind = "/api/v1/bitbucket-datacenter-integrations", "BITBUCKET_DATACENTER"
		body["apiHost"], body["userFacingHost"], body["username"], body["accessToken"] = l.Host, l.Host, l.User, l.Token
	case "azure-devops":
		path, kind = "/api/v1/azure-dev-ops-repo-integrations", "AZURE_DEVOPS"
		body["organizationURL"], body["personalAccessToken"] = l.Host, l.Token
	}
	response, err := s.w.Do(ctx, "A", "h", http.MethodPost, path, body)
	if err != nil {
		return fmt.Errorf("%w: create live integration status%d", harness.ErrStep, response.Status)
	}
	var integration struct {
		ID       string `json:"id"`
		URL      string `json:"webhookUrl"`
		Secret   string `json:"webhookSecret"`
		Password string `json:"webhookPassword"`
	}
	if response.Status != 201 || json.Unmarshal(response.Body, &integration) != nil || integration.ID == "" || integration.URL == "" {
		return fmt.Errorf("%w: live integration did not expose its admin hook configuration", harness.ErrStep)
	}
	secret := integration.Secret
	if provider == "azure-devops" {
		secret = integration.Password
	}
	if secret == "" {
		return fmt.Errorf("%w: live integration has no signing material", harness.ErrStep)
	}
	s.integration, s.secret = integration.ID, crypt.NewValue([]byte(secret))
	s.w.IDs["liveIntegration"] = integration.ID
	s.w.IDs["liveProvider"] = kind
	s.w.IDs["liveNamespace"] = l.Namespace
	s.w.IDs["liveOther"] = l.Other
	directory := s.vcs.HookJournals
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return fmt.Errorf("%w: create lab journal directory", harness.ErrStep)
	}
	if provider == "github" {
		hooks := s.appHooks
		if hooks == nil {
			hooks = githubapp.NewAppHooks
		}
		client, err := hooks(l.User, []byte(l.Token))
		if err != nil {
			return err
		}
		if s.vcs.GitHub == nil {
			return fmt.Errorf("%w: deployment manifest vcs: github readiness and parked URL are missing", harness.ErrStep)
		}
		parked, err := githubapp.ParkingConfig(s.vcs.GitHub.ParkedURL)
		if err != nil {
			return err
		}
		s.lease, err = githubapp.LeaseHook(
			ctx,
			client,
			key,
			s.vcs.GitHub.Ready,
			parked,
			integration.URL,
			filepath.Join(directory, "app-hook-"+kernel.NewULID().String()+".json"),
		)
		if err != nil {
			return err
		}
	} else {
		s.hooks = &lab.TerraformHooks{
			Root: s.vcs.TerraformRoot, Data: s.vcs.TerraformData, Variables: s.vcs.TerraformVariables, Directory: directory,
		}
		if err := s.hooks.Set(ctx, integration.URL, secret); err != nil {
			return err
		}
	}
	nativeToken := l.Token
	if provider == "github" {
		nativeToken = os.Getenv("SEED_TOKEN")
	}
	s.native, err = lab.NewNative(s.w.Suite.T,
		lab.NativeConfig{Provider: provider, Host: l.Host, Namespace: l.Namespace, Repository: l.Repository, User: l.User, Token: nativeToken, CAFile: l.CAFile},
	)
	if err != nil {
		return err
	}
	s.native.HookURL = integration.URL
	if s.hooks != nil {
		s.native.CreatedHooks = s.hooks.Created
	}
	labels := []string{"ghenv:-", "glenv:-"}
	if comments == "enabled" {
		labels = append(labels, "feature:add_plan_pr_comment")
	}
	response, err = s.w.Do(
		ctx,
		"B",
		"h",
		http.MethodPost,
		"/api/v1/stacks",
		map[string]any{
			"input": map[string]any{
				"name":             prefix + "Lab",
				"namespace":        l.Namespace,
				"repository":       l.Repository,
				"branch":           "main",
				"provider":         kind,
				"space":            space,
				"vcsIntegrationId": s.integration,
				"workerPool":       s.w.IDs["pool"],
				"autodeploy":       true,
				"labels":           labels,
				"vendorConfig":     map[string]any{"terraform": map[string]any{"version": deps.Terraform.Version}},
			},
			"manageState": true,
		},
	)
	if err != nil || response.Status != 201 {
		return fmt.Errorf("%w: create live stack status%d", harness.ErrStep, response.Status)
	}
	var stack struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(response.Body, &stack) != nil || stack.ID == "" {
		return fmt.Errorf("%w: the live stack's answer names no ID", harness.ErrStep)
	}
	s.slug = stack.ID
	return deps.Eventually(ctx, "live stack's initial tracked head", func(ctx context.Context) (bool, error) {
		head, err := s.trackedHead(ctx)
		if err != nil {
			return false, err
		}
		s.tracked = head
		return len(head) == 40, nil
	})
}

func (s *liveLabSteps) trackedHead(ctx context.Context) (string, error) {
	r, err := s.w.Do(ctx, "A", "h", http.MethodGet, "/api/v1/stacks/"+url.PathEscape(s.slug), nil)
	if err != nil || r.Status != 200 {
		return "", fmt.Errorf("%w: read live stack status%d", harness.ErrStep, r.Status)
	}
	var v struct {
		Commit struct {
			Hash string `json:"hash"`
		} `json:"trackedCommit"`
	}
	if json.Unmarshal(r.Body, &v) != nil {
		return "", harness.ErrStep
	}
	return v.Commit.Hash, nil
}

func (s *liveLabSteps) push(ctx context.Context, kind string) error {
	if s.native == nil {
		return harness.ErrStep
	}
	branch := "main"
	if kind == "PROPOSED" {
		if s.branch == "" {
			s.branch = "lab-" + strings.ToLower(kernel.NewULID().String())
		}
		branch = s.branch
	}
	if err := s.hold(); err != nil {
		return err
	}
	head, err := s.native.Push(
		ctx,
		s.w.Suite.T,
		s.w.Dir,
		branch,
		kernel.NewULID().String(),
		lab.GitCredentials{User: os.Getenv("SEED_USER"), Token: os.Getenv("SEED_TOKEN"), CAFile: os.Getenv(sourcelab.EnvCAFile)},
	)
	if err != nil {
		return err
	}
	s.w.IDs["liveHead"] = head
	return nil
}

// hold holds the worker's reports when the scenario observes a native
// check pending before them; the pending step releases them.
func (s *liveLabSteps) hold() error {
	if !s.holds {
		return nil
	}
	if s.w.Relay == nil {
		return fmt.Errorf("%w: holding the worker's reports needs the genuine launcher's relay", harness.ErrStep)
	}
	s.w.Relay.Hold()
	return nil
}

// stackRuns are how many runs of the live stack the account's run search
// finds of kind on commit, and the ID of the newest.
func (s *liveLabSteps) stackRuns(ctx context.Context, kind, commit string) (int, string, error) {
	predicate := func(field, constraint, value string) map[string]any {
		return map[string]any{"field": field, "constraint": map[string]any{constraint: []string{value}}}
	}
	r, err := s.w.Do(ctx, "A", "h", http.MethodPost, "/api/v1/runs/search", map[string]any{"input": map[string]any{
		"first": 2,
		"predicates": []any{
			predicate("stack", "stringEquals", s.slug), predicate("type", "enumEquals", kind), predicate("commit", "stringEquals", commit),
		},
	}})
	if err != nil {
		return 0, "", err
	}
	var page struct {
		Edges []struct {
			Node struct {
				Run struct {
					ID string `json:"id"`
				} `json:"run"`
			} `json:"node"`
		} `json:"edges"`
		Total int `json:"total"`
	}
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &page) != nil || len(page.Edges) > page.Total {
		return 0, "", fmt.Errorf("%w: the live stack's runs are unreadable: status %d", harness.ErrStep, r.Status)
	}
	if len(page.Edges) == 0 {
		return page.Total, "", nil
	}
	return page.Total, page.Edges[0].Node.Run.ID, nil
}

func (s *liveLabSteps) run(ctx context.Context, kind, name string) error {
	head := s.w.IDs["liveHead"]
	err := deps.Eventually(ctx, "one run from the native signed push", func(ctx context.Context) (bool, error) {
		count, id, err := s.stackRuns(ctx, kind, head)
		if err != nil {
			return false, err
		}
		if count > 1 {
			return false, fmt.Errorf("%w: native push created duplicate runs", deps.ErrPermanent)
		}
		if count == 1 {
			parsed, err := kernel.ParseULID(id)
			if err != nil {
				return false, fmt.Errorf("%w: the live run's ID: %w", deps.ErrPermanent, err)
			}
			s.w.IDs[name] = parsed.String()
		}
		return count == 1, nil
	})
	if err != nil {
		return err
	}
	if kind == "TRACKED" {
		s.tracked = head
	}
	return deps.Eventually(
		ctx,
		"tracked commit remains correct for native push type",
		func(ctx context.Context) (bool, error) { got, err := s.trackedHead(ctx); return got == s.tracked, err },
	)
}

func (s *liveLabSteps) checkName(ctx context.Context, run string) (string, error) {
	var kind string
	if err := s.w.Row(
		ctx,
		`SELECT type FROM runs WHERE account_id=$1 AND id=$2`,
		[]any{harness.UUIDOf(harness.AccountAdmin.Account), harness.UUIDOf(s.w.IDs[run])},
		&kind,
	); err != nil {
		return "", err
	}
	name := "infraweave/lab"
	if kind == "TRACKED" {
		name += "/tracked"
	}
	return name, nil
}

func (s *liveLabSteps) pendingCheck(ctx context.Context, run string) error {
	name, err := s.checkName(ctx, run)
	if err != nil {
		return err
	}
	stack, err := s.stackID(ctx)
	if err != nil {
		return err
	}
	err = deps.Eventually(ctx, "single native check before releasing genuine worker report", func(ctx context.Context) (bool, error) {
		items, err := s.native.Checks(ctx, s.w.IDs["liveHead"], name)
		if err != nil {
			return false, err
		}
		current, found, err := lab.CurrentCheck(s.provider, items, s.public+"/api/v1/runs/"+s.w.IDs[run], stack)
		if err != nil {
			return false, fmt.Errorf("%w: current native check: %w", deps.ErrPermanent, err)
		}
		if !found {
			return false, nil
		}
		if slices.Contains([]string{"queued", "in_progress", "pending", "running", "INPROGRESS"}, current.State) {
			s.pending[run] = current.ID
			return true, nil
		}
		return false, nil
	})
	if err != nil {
		return err
	}
	s.w.Relay.Release()
	return nil
}

func (s *liveLabSteps) successCheck(ctx context.Context, run string) error {
	if err := s.settledFeedback(ctx, run); err != nil {
		return err
	}
	name, err := s.checkName(ctx, run)
	if err != nil {
		return err
	}
	stack, err := s.stackID(ctx)
	if err != nil {
		return err
	}
	return deps.Eventually(ctx, "single successful current native check resource", func(ctx context.Context) (bool, error) {
		items, err := s.native.Checks(ctx, s.w.IDs["liveHead"], name)
		if err != nil {
			return false, err
		}
		current, found, err := lab.CurrentCheck(s.provider, items, s.public+"/api/v1/runs/"+s.w.IDs[run], stack)
		if err != nil {
			return false, fmt.Errorf("%w: current native check: %w", deps.ErrPermanent, err)
		}
		if !found || !slices.Contains([]string{"success", "SUCCESSFUL", "succeeded"}, current.State) {
			return false, nil
		}
		if s.pending[run] == "" {
			return false, fmt.Errorf("%w: no observed initial native resource", deps.ErrPermanent)
		}
		if (s.provider == "github" || strings.HasPrefix(s.provider, "bitbucket-")) && current.ID != s.pending[run] {
			return false, fmt.Errorf("%w: native check resource was replaced", deps.ErrPermanent)
		}
		return true, nil
	})
}

func (s *liveLabSteps) settledFeedback(ctx context.Context, run string) error {
	return deps.Eventually(ctx, "live run event fanout and native feedback complete", func(ctx context.Context) (bool, error) {
		var events, pending int
		var consumed bool
		err := s.w.Row(
			ctx,
			`SELECT count(*),coalesce(bool_and(e.fanned_out_at IS NOT NULL AND EXISTS(SELECT 1 FROM event_consumptions c WHERE c.account_id=e.account_id AND c.event_id=e.id AND c.consumer='events.sinks')),false),(SELECT count(*) FROM jobs j WHERE j.account_id=$1 AND j.state<>'succeeded' AND ((j.kind='events.consume' AND j.payload->>'consumer'='events.sinks') OR j.kind LIKE 'vcs.report_%')) FROM events e WHERE e.account_id=$1 AND e.kind='run_updated' AND e.subject_kind='run' AND e.subject_id=$2`,
			[]any{harness.UUIDOf(harness.AccountAdmin.Account), s.w.IDs[run]},
			&events,
			&consumed,
			&pending,
		)
		return events > 0 && consumed && pending == 0, err
	})
}

// stackID is the live stack's own ID, which a GitHub check carries as its
// external ID and the API, naming stacks by slug, never returns.
func (s *liveLabSteps) stackID(ctx context.Context) (string, error) {
	if s.stack != "" {
		return s.stack, nil
	}
	var id kernel.ULID
	if err := s.w.Row(ctx, `SELECT id FROM stacks WHERE account_id=$1 AND slug=$2`, []any{harness.UUIDOf(harness.AccountAdmin.Account), s.slug}, &id); err != nil {
		return "", err
	}
	s.stack = id.String()
	return s.stack, nil
}

func (s *liveLabSteps) runCount(ctx context.Context) (int, error) {
	stack, err := s.stackID(ctx)
	if err != nil {
		return 0, err
	}
	var count int
	err = s.w.Row(ctx, `SELECT count(*) FROM runs WHERE account_id=$1 AND stack_id=$2`, []any{harness.UUIDOf(harness.AccountAdmin.Account), harness.UUIDOf(stack)}, &count)
	return count, err
}

func (s *liveLabSteps) open(ctx context.Context) error {
	before, err := s.runCount(ctx)
	if err != nil {
		return err
	}
	s.request, err = s.native.OpenPullRequest(ctx, s.branch)
	if err != nil {
		return err
	}
	if err := s.requestHead(ctx); err != nil {
		return err
	}
	if err := s.settledDeliveries(ctx); err != nil {
		return err
	}
	after, err := s.runCount(ctx)
	if err != nil || before != after {
		return fmt.Errorf("%w: opening the native request created another run", harness.ErrStep)
	}
	return nil
}

// requestHead waits until the live stack lists the request open at the
// pushed head. A stack lists the open requests of its integration's
// repository against its tracked branch that have a run on a recorded
// head, which the pushed head has.
func (s *liveLabSteps) requestHead(ctx context.Context) error {
	return deps.Eventually(ctx, "native request head retained before planning", func(ctx context.Context) (bool, error) {
		r, err := s.w.Do(ctx, "A", "h", http.MethodGet, "/api/v1/stacks/"+url.PathEscape(s.slug), nil)
		if err != nil {
			return false, err
		}
		var stack struct {
			PullRequests []struct {
				ID      string `json:"id"`
				HeadSHA string `json:"headSHA"` //nolint:tagliatelle // the API's own member name
			} `json:"pullRequests"`
		}
		if r.Status != http.StatusOK || json.Unmarshal(r.Body, &stack) != nil {
			return false, fmt.Errorf("%w: read live stack status%d", harness.ErrStep, r.Status)
		}
		for _, request := range stack.PullRequests {
			if request.ID == strconv.Itoa(s.request) && request.HeadSHA == s.w.IDs["liveHead"] {
				return true, nil
			}
		}
		return false, nil
	})
}

func (s *liveLabSteps) settledDeliveries(ctx context.Context) error {
	return deps.Eventually(ctx, "native delivery parent and child jobs completed", func(ctx context.Context) (bool, error) {
		var pending int
		err := s.w.Row(
			ctx,
			`SELECT count(*) FROM jobs WHERE account_id=$1 AND kind IN ('vcs.process_delivery','vcs.evaluate_event') AND state<>'succeeded'`,
			[]any{harness.UUIDOf(harness.AccountAdmin.Account)},
			&pending,
		)
		return pending == 0, err
	})
}

func (s *liveLabSteps) planComment(ctx context.Context, run string) error {
	return deps.Eventually(ctx, "one persisted native plan comment per run", func(ctx context.Context) (bool, error) {
		items, err := s.native.Comments(ctx, s.request)
		if err != nil {
			return false, err
		}
		count := 0
		for _, v := range items {
			if strings.Contains(v.Body, "<!-- infraweave:plan:"+s.w.IDs[run]+" -->") {
				count++
				if !strings.Contains(v.Body, "Plan:") && !strings.Contains(v.Body, "No changes") {
					return false, fmt.Errorf("%w: native comment omits genuine planning log", deps.ErrPermanent)
				}
			}
		}
		if count > 1 {
			return false, fmt.Errorf("%w: duplicate native plan comments", deps.ErrPermanent)
		}
		return count == 1, nil
	})
}

func (s *liveLabSteps) previousComment(ctx context.Context, first, second string) error {
	if err := s.planComment(ctx, first); err != nil {
		return err
	}
	if err := s.planComment(ctx, second); err != nil {
		return err
	}
	if s.provider != "github" {
		return nil
	}
	return deps.Eventually(ctx, "earlier native GitHub plan comment minimized", func(ctx context.Context) (bool, error) {
		items, err := s.native.Comments(ctx, s.request)
		if err != nil {
			return false, err
		}
		for _, v := range items {
			if strings.Contains(v.Body, "<!-- infraweave:plan:"+s.w.IDs[first]+" -->") {
				return s.native.Minimized(ctx, v.NodeID)
			}
		}
		return false, nil
	})
}

func (s *liveLabSteps) ordinaryComment(ctx context.Context) error {
	before, err := s.runCount(ctx)
	if err != nil {
		return err
	}
	marker := "ordinary lab delivery proof " + kernel.NewULID().String()
	created, err := s.native.Comment(ctx, s.request, marker)
	if err != nil {
		return err
	}
	s.commentMarker, s.commentCreated = marker, created
	err = deps.Eventually(ctx, "verified native PR comment stored and dispatched", func(ctx context.Context) (bool, error) {
		var body, signature []byte
		err := s.w.Row(
			ctx,
			`SELECT body,signature FROM vcs_deliveries WHERE account_id=$1 AND integration_id=$2 AND state='dispatched' AND position(convert_to($3,'UTF8') IN body)>0 ORDER BY received_at DESC LIMIT 1`,
			[]any{harness.UUIDOf(harness.AccountAdmin.Account), harness.UUIDOf(s.integration), marker},
			&body,
			&signature,
		)
		if err != nil {
			return false, err
		}
		h := hmac.New(sha256.New, s.secret.Reveal())
		_, _ = h.Write(body)
		wanted := hex.EncodeToString(h.Sum(nil))
		if s.provider == "github" || strings.HasPrefix(s.provider, "bitbucket-") {
			wanted = "sha256=" + wanted
		}
		return hmac.Equal(signature, []byte(wanted)), nil
	})
	if err != nil {
		return err
	}
	if err := s.settledDeliveries(ctx); err != nil {
		return err
	}
	after, err := s.runCount(ctx)
	if err != nil || after != before {
		return fmt.Errorf("%w: ordinary native comment started a run", harness.ErrStep)
	}
	return nil
}

// after leaves the relay's held reports held: releasing one here wakes its
// runner to exit by itself just as the launcher's teardown kills it and
// hands its workspace back. The relay releases them as it closes, once
// their runners are gone.
func (s *liveLabSteps) after(ctx context.Context, _ *godog.Scenario, failed error) (context.Context, error) {
	var cleanup error
	if failed != nil && s.w.Suite != nil {
		cleanup = s.keepEvidence(ctx)
	}
	if s.lease != nil {
		cleanup = errors.Join(cleanup, s.lease.Restore(ctx))
	}
	if s.hooks != nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 90*time.Second)
		cleanup = errors.Join(cleanup, s.hooks.Set(cleanupCtx, "", ""))
		cancel()
	}
	if s.ingress != nil {
		cleanup = errors.Join(cleanup, s.ingress.Close(ctx))
	}
	return ctx, cleanup
}

// keepEvidence writes the listener's deliveries and connection counts, the
// queue's unfinished jobs and waiting sessions of the database the servers
// use and, on GitLab, the hooks' events, Sidekiq's metrics and GitLab's own
// error for each delivery it could not make and, on Azure DevOps, the state
// and notification history of each service hook subscription for the
// listener or created by the hooks root, beside the failed scenario's
// evidence, with the ordinary comment's marker and creation time when the
// scenario posted one. It runs before the hooks are removed, since GitLab
// drops a hook's events with it.
func (s *liveLabSteps) keepEvidence(ctx context.Context) error {
	secrets := []string{os.Getenv(sourcelab.EnvToken), os.Getenv("SEED_TOKEN"), string(s.secret.Reveal())}
	var container lab.ContainerReader
	if name := os.Getenv(sourcelab.EnvContainer); name != "" {
		container = lab.DockerContainer("docker", name)
	}
	var jobs lab.DatabaseReader
	if db := s.w.TakenQuerier(); db != nil {
		jobs = db.Query
	}
	dir := filepath.Join(s.w.Suite.Out, harness.Slug(s.w.Name))
	var commentErr error
	if s.commentMarker != "" {
		commentErr = lab.WriteNativeComment(dir, s.commentMarker, s.commentCreated)
	}
	return errors.Join(commentErr, lab.WriteFailureEvidence(ctx, dir, s.ingress, s.native, os.Getenv("SEED_TOKEN"), container, jobs, secrets...))
}
