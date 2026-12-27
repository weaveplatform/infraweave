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
	// kinds are the type of each run the scenario kept, by its name.
	kinds map[string]string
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

// pendingCheckStep proves the check pending before its outcome: on the
// process target by holding the worker's reports until the check reads
// pending, and on a deployed target, whose worker is not the scenario's
// to hold, from the provider's own record of the check's states.
const pendingCheckStep = `^the live native check for run "(\w+)" is pending before its worker reports$`

var pendingCheck = regexp.MustCompile(pendingCheckStep)

// The native states of a check whose run failed or was discarded, across
// the providers.
var failedStates = []string{"failure", "failed", "FAILED"}

// requestEvents and commentEvents are each provider's webhook event of a
// pull request opening and of a comment on one, as a delivery lists it.
var (
	requestEvents = map[string]string{
		"github": "pull_request", "gitlab": "Merge Request Hook", "bitbucket-cloud": "pullrequest:created",
		"bitbucket-data-center": "pr:opened", "azure-devops": "git.pullrequest.created",
	}
	commentEvents = map[string]string{
		"github": "issue_comment", "gitlab": "Note Hook", "bitbucket-cloud": "pullrequest:comment_created",
		"bitbucket-data-center": "pr:comment:added", "azure-devops": "ms.vss-code.git-pullrequest-comment-event",
	}
)

func (s *liveLabSteps) register(sc *godog.ScenarioContext) {
	s.pending, s.kinds = map[string]string{}, map[string]string{}
	sc.Before(s.before)
	sc.After(s.after)
	sc.Step(`^the live lab's worker pool is ready$`, s.pool)
	sc.Step(`^a live "(github|gitlab|bitbucket-cloud|bitbucket-data-center|azure-devops)" lab integration and stack with plan comments "(enabled|disabled)"$`, s.setup)
	sc.Step(`^the live lab pushes a "(TRACKED|PROPOSED)" commit$`, s.push)
	sc.Step(`^the live signed push creates exactly one "(TRACKED|PROPOSED)" run kept as "(\w+)"$`, s.run)
	sc.Step(pendingCheckStep, s.pendingCheck)
	sc.Step(`^the live native check for run "(\w+)" reaches success in its original resource$`, s.successCheck)
	sc.Step(`^the live native check for run "(\w+)" reaches its failed outcome$`, s.failedCheck)
	sc.Step(`^the live lab opens its pull request without another run$`, s.open)
	sc.Step(`^the live request has the current pushed head before planning completes$`, s.requestHead)
	sc.Step(`^the live request has exactly one native plan comment for run "(\w+)"$`, s.planComment)
	sc.Step(`^the live request keeps both runs "(\w+)" and "(\w+)" with its earlier GitHub plan minimized$`, s.previousComment)
	sc.Step(`^an ordinary live pull request comment is stored and starts no run$`, s.ordinaryComment)
	s.registerPolicies(sc)
}

// pool readies the worker pool the live stack runs on: on the process
// target a pool of the scenario's own and its launcher, whose relay holds
// the worker's reports; a deployed target's is attached pool 1 of the
// first worker pool cloud the manifest's workers section names, kept by
// its pool ID. The manifest names a pool by its WorkerPool resource, and
// the server binds a stack only to the ID that resource's status records.
// With no workers section it readies nothing, and the stack's setup
// fails naming the missing attached pool.
func (s *liveLabSteps) pool() godog.Steps {
	if s.w.Deployed() {
		hosting, err := s.w.Suite.Deployment.WorkerHosting()
		if err != nil {
			return godog.Steps{}
		}
		return godog.Steps{`the worker pool "pool" is attached pool 1 on the worker pool cloud "` + hosting[0].Provider + `"`}
	}
	return godog.Steps{
		`a certificate signing request for a P-256 key is kept as "csr"`,
		`token "h" sends "POST /api/v1/worker-pools" with '{"name":"{prefix}Builders","space":"{space}","certificateSigningRequest":"{csr}"}' through A`,
		`it answers 201`,
		`the answer's id names "pool"`,
		`token "h" starts the launcher "l" of the pool "pool" with the key of "csr" through A`,
		`token "h" eventually reads the worker "l" of the pool "pool" as "IDLE" through B`,
	}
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
// deployed target it is the attached pool whose ID {pool} expands to, as
// the step `the worker pool "pool" is attached pool 1 on the worker pool
// cloud` keeps it.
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
	if _, err := s.w.Suite.Deployment.WorkerHosting(); err != nil {
		return fmt.Errorf("%w: a deployed target's live lab runs on an attached worker pool: %w", harness.ErrStep, err)
	}
	if s.w.IDs["pool"] == "" {
		return fmt.Errorf("%w: a deployed target's live lab runs on an attached worker pool, which the live lab's worker pool step keeps", harness.ErrStep)
	}
	return nil
}

// requestDelay holds a deployed target's plan until the provider has
// announced the pull request the scenario opens once the run exists. A plan
// comments only on requests known when it ends, and Azure DevOps took up to
// nine seconds from the push to announce one, longer than the lab's plan.
// The process target holds the worker's reports instead.
const requestDelay = "sleep 20"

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
	if response.Status != 201 {
		return fmt.Errorf("%w: create live integration answered %d: %s", harness.ErrStep, response.Status, response.Body)
	}
	if json.Unmarshal(response.Body, &integration) != nil || integration.ID == "" || integration.URL == "" {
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
	native := lab.NativeConfig{
		Provider: provider, Host: l.Host, Namespace: l.Namespace, Repository: l.Repository, User: l.User, Token: l.Token, CAFile: l.CAFile,
	}
	if provider == "github" {
		// l.User and l.Token are the App's ID and private key.
		native.Token = ""
		if native.Tokens, err = githubapp.InstallationTokens(l.User, []byte(l.Token), l.Namespace, l.Repository); err != nil {
			return err
		}
	}
	s.native, err = lab.NewNative(s.w.Suite.T, native)
	if err != nil {
		return err
	}
	s.native.HookURL = integration.URL
	if s.hooks != nil {
		s.native.CreatedHooks = s.hooks.Created
	}
	labels := []string{"ghenv:-", "glenv:-"}
	beforePlan := []string{}
	if comments == "enabled" {
		labels = append(labels, "feature:add_plan_pr_comment")
		if s.w.Deployed() {
			beforePlan = append(beforePlan, requestDelay)
		}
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
				"beforePlan":       beforePlan,
				"vendorConfig":     map[string]any{"terraform": map[string]any{"version": deps.Terraform.Version}},
			},
			"manageState": true,
		},
	)
	if err != nil {
		return fmt.Errorf("%w: create live stack: %w", harness.ErrStep, err)
	}
	if response.Status != 201 {
		return fmt.Errorf("%w: create live stack answered %d: %s", harness.ErrStep, response.Status, response.Body)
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
// check pending before them; the pending step releases them. A deployed
// target's worker is not the scenario's to hold.
func (s *liveLabSteps) hold() error {
	if !s.holds || s.w.Deployed() {
		return nil
	}
	if s.w.Relay == nil {
		return fmt.Errorf("%w: holding the worker's reports needs the genuine launcher's relay", harness.ErrStep)
	}
	s.w.Relay.Hold()
	return nil
}

// searchRuns sends the account's run search with input through A and
// answers its first answer that is not a 429. The search draws on the
// expensive rate-limit budget, which a step's own polling of it spends,
// so a 429 waits the server's Retry-After and searches again until ctx
// ends; a missing, zero or unreadable Retry-After waits one second, the
// budget's refill at its default rate.
func (s *liveLabSteps) searchRuns(ctx context.Context, input map[string]any) (harness.Response, error) {
	for {
		r, err := s.w.Do(ctx, "A", "h", http.MethodPost, "/api/v1/runs/search", map[string]any{"input": input})
		if err != nil || r.Status != http.StatusTooManyRequests {
			return r, err
		}
		wait := time.Second
		if n, err := strconv.Atoi(r.Header.Get("Retry-After")); err == nil && n > 0 {
			wait = time.Duration(n) * time.Second
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return harness.Response{}, fmt.Errorf("%w: the live stack's runs are unreadable: status %d until %w",
				harness.ErrStep, http.StatusTooManyRequests, ctx.Err())
		case <-t.C:
		}
	}
}

// stackRuns are how many runs of the live stack the account's run search
// finds of kind on commit, and the ID of the newest.
func (s *liveLabSteps) stackRuns(ctx context.Context, kind, commit string) (int, string, error) {
	predicate := func(field, constraint, value string) map[string]any {
		return map[string]any{"field": field, "constraint": map[string]any{constraint: []string{value}}}
	}
	r, err := s.searchRuns(ctx, map[string]any{
		"first": 2,
		"predicates": []any{
			predicate("stack", "stringEquals", s.slug), predicate("type", "enumEquals", kind), predicate("commit", "stringEquals", commit),
		},
	})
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

// liveRun waits for the one run of kind on commit and answers its ID. The
// search reads its page before it counts, so a new run may be counted and
// not yet listed: only a listed run ends the wait.
func (s *liveLabSteps) liveRun(ctx context.Context, kind, commit string) (string, error) {
	var out string
	err := deps.Eventually(ctx, "one run from the native signed push", func(ctx context.Context) (bool, error) {
		count, id, err := s.stackRuns(ctx, kind, commit)
		if err != nil {
			return false, err
		}
		if count > 1 {
			return false, fmt.Errorf("%w: native push created duplicate runs", deps.ErrPermanent)
		}
		if id == "" {
			return false, nil
		}
		parsed, err := kernel.ParseULID(id)
		if err != nil {
			return false, fmt.Errorf("%w: the live run's ID: %w", deps.ErrPermanent, err)
		}
		out = parsed.String()
		return true, nil
	})
	return out, err
}

func (s *liveLabSteps) run(ctx context.Context, kind, name string) error {
	head := s.w.IDs["liveHead"]
	id, err := s.liveRun(ctx, kind, head)
	if err != nil {
		return err
	}
	s.w.IDs[name], s.kinds[name] = id, kind
	if kind == "TRACKED" {
		s.tracked = head
	}
	return deps.Eventually(
		ctx,
		"tracked commit remains correct for native push type",
		func(ctx context.Context) (bool, error) { got, err := s.trackedHead(ctx); return got == s.tracked, err },
	)
}

// checkName is the native check's name for the run the scenario kept as
// run: the product names it for the live stack's slug, which a deployed
// target prefixes, and for the run's type.
func (s *liveLabSteps) checkName(run string) (string, error) {
	kind, ok := s.kinds[run]
	if !ok {
		return "", fmt.Errorf("%w: the scenario kept no live run %q", harness.ErrStep, run)
	}
	name := "infraweave/" + s.slug
	if kind == "TRACKED" {
		name += "/tracked"
	}
	return name, nil
}

// currentCheck is the native check of run now, when the provider has one.
// A GitHub check is bound to the live stack twice on the process target,
// by its external ID and through its details URL; a deployed target
// serves no stack's own ID, so there its details URL alone binds it.
func (s *liveLabSteps) currentCheck(ctx context.Context, run string) (lab.NativeCheck, bool, error) {
	name, err := s.checkName(run)
	if err != nil {
		return lab.NativeCheck{}, false, err
	}
	stack := ""
	if !s.w.Deployed() {
		if stack, err = s.stackID(ctx); err != nil {
			return lab.NativeCheck{}, false, err
		}
	}
	items, err := s.native.Checks(ctx, s.w.IDs["liveHead"], name)
	if err != nil {
		return lab.NativeCheck{}, false, err
	}
	current, found, err := lab.CurrentCheck(s.provider, items, s.public+"/api/v1/runs/"+s.w.IDs[run], stack)
	if err != nil {
		return lab.NativeCheck{}, false, fmt.Errorf("%w: current native check: %w", deps.ErrPermanent, err)
	}
	if found && s.provider == "github" {
		if err := s.bound(ctx, current); err != nil {
			return lab.NativeCheck{}, false, err
		}
	}
	return current, found, nil
}

// bound holds a GitHub check to the live stack through its details URL:
// the run's URL, whose stack the API answers.
func (s *liveLabSteps) bound(ctx context.Context, check lab.NativeCheck) error {
	run, ok := strings.CutPrefix(check.URL, strings.TrimRight(s.public, "/"))
	if !ok || !strings.HasPrefix(run, "/api/v1/runs/") {
		return fmt.Errorf("%w: the check's details URL %q is not a run of %s", deps.ErrPermanent, check.URL, s.public)
	}
	r, err := s.w.Do(ctx, "A", "h", http.MethodGet, run+"/stack", nil)
	if err != nil {
		return fmt.Errorf("%w: read the stack of the check's run: %w", harness.ErrStep, err)
	}
	var stack struct {
		ID string `json:"id"`
	}
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &stack) != nil || stack.ID != s.slug {
		return fmt.Errorf("%w: the check's run belongs to stack %q, not the live stack %q", deps.ErrPermanent, stack.ID, s.slug)
	}
	return nil
}

// pendingCheck proves the native check of run pending before its worker
// reports. On the process target the worker's reports are held until the
// check reads pending, then released. A deployed target's worker reports
// when it does, so the check is read until it is pending now or the
// provider's own timestamps or status history show it pending before its
// current state.
func (s *liveLabSteps) pendingCheck(ctx context.Context, run string) error {
	name, err := s.checkName(run)
	if err != nil {
		return err
	}
	err = deps.Eventually(ctx, "single native check pending before the worker's report", func(ctx context.Context) (bool, error) {
		current, found, err := s.currentCheck(ctx, run)
		if err != nil || !found {
			return false, err
		}
		pending := slices.Contains(lab.PendingStates, current.State)
		if !pending && s.w.Deployed() {
			if pending, err = s.native.WasPending(ctx, s.w.IDs["liveHead"], name, current); err != nil {
				return false, fmt.Errorf("%w: the check's history: %w", deps.ErrPermanent, err)
			}
			if !pending {
				return false, fmt.Errorf("%w: the provider records the check %s only as %s", deps.ErrPermanent, current.ID, current.State)
			}
		}
		if pending {
			s.pending[run] = current.ID
		}
		return pending, nil
	})
	if err != nil {
		return err
	}
	if !s.w.Deployed() {
		s.w.Relay.Release()
	}
	return nil
}

// successCheck reads the native check of run until it succeeds in the
// resource the pending step saw. On the process target it first waits
// for the event sink and the report jobs to settle, which only the
// database serves; a deployed target reads the check until it succeeds.
func (s *liveLabSteps) successCheck(ctx context.Context, run string) error {
	if !s.w.Deployed() {
		if err := s.settledFeedback(ctx, run); err != nil {
			return err
		}
	}
	return deps.Eventually(ctx, "single successful current native check resource", func(ctx context.Context) (bool, error) {
		current, found, err := s.currentCheck(ctx, run)
		if err != nil {
			return false, err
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

// failedCheck reads the native check of run until it reaches the failed
// state a discarded run reports, in the resource the pending step saw.
// On the process target it first waits for the event sink and the report
// jobs to settle, which only the database serves.
func (s *liveLabSteps) failedCheck(ctx context.Context, run string) error {
	if !s.w.Deployed() {
		if err := s.settledFeedback(ctx, run); err != nil {
			return err
		}
	}
	return deps.Eventually(ctx, "the discarded run's native check failed", func(ctx context.Context) (bool, error) {
		current, found, err := s.currentCheck(ctx, run)
		if err != nil || !found || !slices.Contains(failedStates, current.State) {
			return false, err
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
// external ID and the API, naming stacks by slug, never returns; only the
// process target's database serves it.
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

// runCount is how many runs of the live stack the account's run search
// finds.
func (s *liveLabSteps) runCount(ctx context.Context) (int, error) {
	r, err := s.searchRuns(ctx, map[string]any{
		"first":      1,
		"predicates": []any{map[string]any{"field": "stack", "constraint": map[string]any{"stringEquals": []string{s.slug}}}},
	})
	if err != nil {
		return 0, err
	}
	var page struct {
		Total int `json:"total"`
	}
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &page) != nil {
		return 0, fmt.Errorf("%w: the live stack's runs are unreadable: status %d", harness.ErrStep, r.Status)
	}
	return page.Total, nil
}

// deliveryIDs are the live integration's deliveries the API lists now.
func (s *liveLabSteps) deliveryIDs(ctx context.Context) (map[string]bool, error) {
	listed, err := listDeliveries(ctx, s.w, "A", "h", s.integration)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(listed))
	for _, d := range listed {
		seen[d.ID] = true
	}
	return seen, nil
}

// settledSince waits until the deliveries API lists every live delivery
// not in seen SETTLED, one of them of event: none of them can still
// create a run.
func (s *liveLabSteps) settledSince(ctx context.Context, seen map[string]bool, event string) error {
	_, err := settledDeliveries(ctx, s.w, "A", "h", s.integration, "the live "+event+" deliveries",
		func(d listedDelivery) bool { return !seen[d.ID] },
		func(settled []listedDelivery) bool {
			return slices.ContainsFunc(settled, func(d listedDelivery) bool { return d.Event == event })
		})
	return err
}

func (s *liveLabSteps) open(ctx context.Context) error {
	before, err := s.runCount(ctx)
	if err != nil {
		return err
	}
	seen, err := s.deliveryIDs(ctx)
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
	if err := s.settledSince(ctx, seen, requestEvents[s.provider]); err != nil {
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

// ordinaryComment posts an ordinary comment on the live request and proves
// it stored and settled with no run. On the process target the stored
// delivery holding the comment's marker is read from the database, which
// alone keeps a delivery's body and signature, and its signature is
// checked against the body. A deployed target lists a delivery only once
// it is verified, so there the listed comment delivery is the proof of
// its signature.
func (s *liveLabSteps) ordinaryComment(ctx context.Context) error {
	before, err := s.runCount(ctx)
	if err != nil {
		return err
	}
	seen, err := s.deliveryIDs(ctx)
	if err != nil {
		return err
	}
	marker := "ordinary lab delivery proof " + kernel.NewULID().String()
	created, err := s.native.Comment(ctx, s.request, marker)
	if err != nil {
		return err
	}
	s.commentMarker, s.commentCreated = marker, created
	if !s.w.Deployed() {
		if err := s.signedComment(ctx, marker); err != nil {
			return err
		}
	}
	if err := s.settledSince(ctx, seen, commentEvents[s.provider]); err != nil {
		return err
	}
	after, err := s.runCount(ctx)
	if err != nil || after != before {
		return fmt.Errorf("%w: ordinary native comment started a run", harness.ErrStep)
	}
	return nil
}

// signedComment waits until the database holds a dispatched delivery
// whose body carries marker and whose signature is the body's under the
// integration's secret.
func (s *liveLabSteps) signedComment(ctx context.Context, marker string) error {
	return deps.Eventually(ctx, "verified native PR comment stored and dispatched", func(ctx context.Context) (bool, error) {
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
