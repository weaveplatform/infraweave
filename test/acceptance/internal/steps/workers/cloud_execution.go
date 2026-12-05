package workers

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/weaveplatform/infraweave/pkg/sdk"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
)

const (
	cloudFixtureRepo = "https://github.com/weaveplatform/infraweave.git"
	cloudFixturePath = "test/fixtures/policy-capture-project"
	cloudOutput      = "infraweave-policy-capture"
	cloudLogMarker   = "cloud-worker-pod: "
)

type cloudExecution struct {
	hosting  deployment.WorkerHosting
	client   *sdk.Client
	outside  *sdk.Client
	signed   *http.Client
	name     string
	space    string
	coverage string
}

type cloudExecutionEvidence struct {
	Provider      string `json:"provider"`
	ClusterSHA256 string `json:"clusterSha256"`
	Namespace     string `json:"namespace"`
	Pool          string `json:"pool"`
	Worker        string `json:"worker"`
	Pod           string `json:"pod"`
	PodUID        string `json:"podUid"`
	Image         string `json:"image"`
	Run           string `json:"run"`
	Stack         string `json:"stack"`
	Output        string `json:"output"`
}

type cloudPoolView struct {
	ID         string `json:"id"`
	Managed    bool   `json:"managedByK8sController"`
	Management *struct {
		Namespace   string `json:"namespace"`
		ResourceUID string `json:"resourceUID"` //nolint:tagliatelle // public API field
	} `json:"management"`
}

type cloudStackView struct {
	ID      string `json:"id"`
	Outputs []struct {
		ID    string  `json:"id"`
		Value *string `json:"value"`
	} `json:"outputs"`
}

type cloudRunView struct {
	ID       string `json:"id"`
	Stack    string `json:"stackId"`
	State    string `json:"state"`
	Finished bool   `json:"finished"`
	Commit   struct {
		Hash string `json:"hash"`
	} `json:"commit"`
}

func (w *workerSteps) proveCloudExecution(ctx context.Context, token, outside string) error {
	if w.w.Tokens[token] == "" || w.w.Tokens[outside] == "" {
		return fmt.Errorf("%w: worker execution needs a token from each account", harness.ErrStep)
	}
	hosting, err := w.w.Suite.Manifest.WorkerHosting()
	if err != nil {
		return fmt.Errorf("read the worker attachments: %w", err)
	}
	client, err := w.w.Client("A", w.w.Tokens[token])
	if err != nil {
		return fmt.Errorf("open the run account's client: %w", err)
	}
	foreign, err := w.w.Client("B", w.w.Tokens[outside])
	if err != nil {
		return fmt.Errorf("open the other account's client: %w", err)
	}
	results := make([]cloudExecutionEvidence, len(hosting))
	group, ctx := errgroup.WithContext(ctx)
	for i, entry := range hosting {
		group.Go(func() error {
			run := cloudExecution{
				hosting: entry, client: client, outside: foreign, signed: w.w.SignedClient(),
				name: w.w.IDs[harness.PrefixID] + entry.Provider + "-worker", space: w.w.IDs[harness.SpaceID],
				coverage: filepath.Join(w.w.Suite.CoverDir, "run-pods"),
			}
			got, err := run.run(ctx)
			if err != nil {
				return fmt.Errorf("%s worker execution: %w", entry.Provider, err)
			}
			results[i] = got
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return fmt.Errorf("run tracked worker proofs: %w", err)
	}
	raw, err := evidence.MarshalJSON(results)
	if err != nil {
		return fmt.Errorf("encode worker evidence: %w", err)
	}
	if err := evidence.WritePrivate(filepath.Join(w.w.Dir, "cloud-worker-execution.json"), raw); err != nil {
		return fmt.Errorf("write worker evidence: %w", err)
	}
	return nil
}

func (e cloudExecution) run(ctx context.Context) (cloudExecutionEvidence, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Minute)
	defer cancel()
	var result cloudExecutionEvidence
	kube, err := newCloudCluster(e.hosting)
	if err != nil {
		return result, err
	}
	pool, err := kube.waitPool(ctx)
	if err != nil {
		return result, err
	}
	poolPath := "/api/v1/worker-pools/" + url.PathEscape(pool)
	view, err := cloudAPI[cloudPoolView](ctx, e.client, http.MethodGet, poolPath, nil, http.StatusOK)
	if err != nil {
		return result, err
	}
	if view.ID != pool || !view.Managed || view.Management == nil ||
		view.Management.Namespace != e.hosting.Namespace || view.Management.ResourceUID != e.hosting.Execution.PoolUID {
		return result, fmt.Errorf("%w: deployed server returned a different managed pool", harness.ErrStep)
	}
	if err := cloudPrivate(ctx, e.outside, poolPath); err != nil {
		return result, err
	}
	if err := e.verifyForeignPoolBinding(ctx, pool); err != nil {
		return result, err
	}

	stack, err := e.createStack(ctx, pool)
	if err != nil {
		return result, err
	}
	stackPath := "/api/v1/stacks/" + url.PathEscape(stack)
	// Watch from the namespace's current resource version before triggering
	// so a fast Pod can be observed even if it exits before the API responds.
	pods, err := kube.watchRuns(ctx)
	if err != nil {
		return result, err
	}
	defer pods.Stop()
	run, err := cloudAPI[cloudRunView](ctx, e.client, http.MethodPost, stackPath+"/runs",
		map[string]string{"commitSha": e.hosting.Execution.Revision, "runType": "TRACKED", "forceApply": "SINGLE"}, http.StatusOK)
	if err != nil {
		return result, err
	}
	if run.ID == "" {
		return result, fmt.Errorf("%w: tracked run has no ID", harness.ErrStep)
	}
	var executed podExecution
	planning, planningCtx := errgroup.WithContext(ctx)
	planning.Go(func() error {
		got, err := kube.claim(planningCtx, pods, run.ID, pool)
		executed = got
		if err == nil && e.hosting.Execution.Coverage {
			err = kube.collectRunnerCoverage(planningCtx, got, e.coverage)
		}
		return err
	})
	planning.Go(func() error { return e.waitRun(planningCtx, run.ID, stack, "UNCONFIRMED") })
	if err := planning.Wait(); err != nil {
		return result, fmt.Errorf("observe the tracked plan and its Pod: %w", err)
	}
	pods.Stop()
	if _, err := cloudAPI[json.RawMessage](ctx, e.client, http.MethodPost, stackPath+"/runs/confirm",
		map[string]string{"run": run.ID}, http.StatusOK); err != nil {
		return result, err
	}
	if err := e.waitRun(ctx, run.ID, stack, "FINISHED"); err != nil {
		return result, err
	}
	if err := e.verifyResult(ctx, run.ID, stackPath, executed.name); err != nil {
		return result, err
	}
	if err := cloudPrivate(ctx, e.outside, "/api/v1/runs/"+url.PathEscape(run.ID)); err != nil {
		return result, err
	}
	cluster := sha256.Sum256([]byte(e.hosting.ClusterID))
	return cloudExecutionEvidence{
		Provider: e.hosting.Provider, ClusterSHA256: hex.EncodeToString(cluster[:]), Namespace: e.hosting.Namespace,
		Pool: pool, Worker: executed.worker, Pod: executed.name, PodUID: executed.uid, Image: e.hosting.Execution.Image,
		Run: run.ID, Stack: stack, Output: cloudOutput,
	}, nil
}

func (e cloudExecution) createStack(ctx context.Context, pool string) (string, error) {
	stack, err := cloudAPI[cloudStackView](ctx, e.client, http.MethodPost, "/api/v1/stacks",
		e.stackInput(e.name, e.space, pool), http.StatusCreated)
	if err != nil {
		return "", err
	}
	if stack.ID == "" {
		return "", fmt.Errorf("%w: created stack has no ID", harness.ErrStep)
	}
	return stack.ID, nil
}

func (e cloudExecution) stackInput(name, space, pool string) map[string]any {
	input := map[string]any{
		"name": name, "repository": "infraweave", "repositoryURL": cloudFixtureRepo, "branch": "main", "provider": "GIT",
		"projectRoot": cloudFixturePath, "space": space, "workerPool": pool, "runnerImage": e.hosting.Execution.Image,
		"vendorConfig": map[string]any{"terraform": map[string]bool{"externalStateAccessEnabled": true}},
		"beforePlan":   []string{`echo "cloud-worker-pod: $(hostname)"`}, "autodeploy": false,
	}
	if e.hosting.Execution.Coverage {
		input["afterPlan"] = []string{runnerSnapshotCommand + " runner lab-coverage hold"}
	}
	return map[string]any{"input": input, "manageState": true}
}

func (e cloudExecution) verifyForeignPoolBinding(ctx context.Context, pool string) error {
	type spacePage struct {
		Items []struct {
			ID     string  `json:"id"`
			Parent *string `json:"parentSpace"`
		} `json:"items"`
	}
	spaces, err := cloudAPI[spacePage](ctx, e.outside, http.MethodGet, "/api/v1/spaces", nil, http.StatusOK)
	if err != nil {
		return err
	}
	var root string
	for _, space := range spaces.Items {
		if space.Parent == nil {
			root = space.ID
			break
		}
	}
	if root == "" {
		return fmt.Errorf("%w: the other account has no top space", harness.ErrStep)
	}
	res, err := e.outside.Do(ctx, http.MethodPost, "/api/v1/stacks", e.stackInput(e.name+"-outside", root, pool))
	if res == nil {
		return fmt.Errorf("try binding a stack from another account: %w", err)
	}
	if res.Status == http.StatusCreated {
		var stack cloudStackView
		if json.Unmarshal(res.Body, &stack) == nil && stack.ID != "" {
			_, _ = e.outside.Do(ctx, http.MethodDelete, "/api/v1/stacks/"+url.PathEscape(stack.ID), nil)
		}
		return fmt.Errorf("%w: a stack in another account bound to the worker pool", harness.ErrStep)
	}
	type fieldError struct {
		Pointer string `json:"pointer"`
		Reason  string `json:"reason"`
	}
	var problem struct {
		Errors []fieldError `json:"errors"`
	}
	if res.Status != http.StatusUnprocessableEntity || json.Unmarshal(res.Body, &problem) != nil ||
		!slices.Contains(problem.Errors, fieldError{Pointer: "/input/workerPool", Reason: "not-found"}) {
		return fmt.Errorf("%w: the other account's pool binding answered %d without refusing the pool field", harness.ErrStep, res.Status)
	}
	return nil
}

func (e cloudExecution) waitRun(ctx context.Context, run, stack, expected string) error {
	return deps.Eventually(ctx, "tracked run "+run+" in "+expected, func(ctx context.Context) (bool, error) {
		current, err := cloudAPI[cloudRunView](ctx, e.client, http.MethodGet, "/api/v1/runs/"+url.PathEscape(run), nil, http.StatusOK)
		if err != nil {
			return false, err
		}
		if current.ID != run || current.Stack != stack || current.Finished && current.State != expected {
			return false, fmt.Errorf("%w: unexpected identity or terminal state %s", deps.ErrPermanent, current.State)
		}
		if current.State == expected && current.Commit.Hash != e.hosting.Execution.Revision {
			return false, fmt.Errorf("%w: tracked run used a different source revision", deps.ErrPermanent)
		}
		return current.State == expected, nil
	}) //nolint:wrapcheck // Eventually names the run and state
}

func (e cloudExecution) verifyResult(ctx context.Context, run, stackPath, pod string) error {
	if err := deps.Eventually(ctx, "planning log from the worker Pod", func(ctx context.Context) (bool, error) {
		return planningLogNamesPod(ctx, e.client, run, pod)
	}); err != nil {
		return fmt.Errorf("read execution logs: %w", err)
	}
	if err := deps.Eventually(ctx, "the managed stack output", func(ctx context.Context) (bool, error) {
		stack, err := cloudAPI[cloudStackView](ctx, e.client, http.MethodGet, stackPath, nil, http.StatusOK)
		if err != nil {
			return false, err
		}
		for _, output := range stack.Outputs {
			if output.ID == "capture" && output.Value != nil {
				value := strings.Trim(*output.Value, "\"")
				return value == cloudOutput, nil
			}
		}
		return false, nil
	}); err != nil {
		return fmt.Errorf("read deployed stack outputs: %w", err)
	}
	return e.verifyState(ctx, stackPath)
}

func planningLogNamesPod(ctx context.Context, c *sdk.Client, run, pod string) (bool, error) {
	type logPage struct {
		Messages []struct {
			Message string `json:"message"`
		} `json:"messages"`
		NextToken *string `json:"nextToken"`
		Finished  bool    `json:"finished"`
	}
	query := url.Values{"state": {"PLANNING"}, "sanitize": {"true"}}
	for range 20 {
		page, err := cloudAPI[logPage](ctx, c, http.MethodGet,
			"/api/v1/runs/"+url.PathEscape(run)+"/logs?"+query.Encode(), nil, http.StatusOK)
		if err != nil {
			return false, err
		}
		for _, line := range page.Messages {
			if strings.HasSuffix(strings.TrimSpace(line.Message), cloudLogMarker+pod) {
				return true, nil
			}
		}
		if page.NextToken == nil || page.Finished || *page.NextToken == query.Get("token") {
			return false, nil
		}
		query.Set("token", *page.NextToken)
	}
	return false, fmt.Errorf("%w: planning logs exceed the page limit", deps.ErrPermanent)
}

func (e cloudExecution) verifyState(ctx context.Context, stackPath string) error {
	type signedState struct {
		URL string `json:"url"`
	}
	link, err := cloudAPI[signedState](ctx, e.client, http.MethodPost, stackPath+"/state/download-url",
		map[string]any{}, http.StatusOK)
	if err != nil {
		return err
	}
	u, err := url.Parse(link.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return fmt.Errorf("%w: managed state download needs a signed HTTPS URL", harness.ErrStep)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return fmt.Errorf("%w: prepare the managed state download", harness.ErrStep)
	}
	res, err := e.signed.Do(req)
	if err != nil {
		return fmt.Errorf("%w: download the signed managed state", harness.ErrStep)
	}
	defer func() { _ = res.Body.Close() }()
	return assertCloudState(res)
}

func assertCloudState(res *http.Response) error {
	const limit = 1 << 20
	var state struct {
		Version int    `json:"version"`
		Serial  *int   `json:"serial"`
		Lineage string `json:"lineage"`
		Outputs map[string]struct {
			Value string `json:"value"`
		} `json:"outputs"`
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || res.StatusCode != http.StatusOK || len(raw) > limit ||
		json.Unmarshal(raw, &state) != nil || state.Version != 4 || state.Serial == nil || *state.Serial < 0 ||
		state.Lineage == "" || state.Outputs["capture"].Value != cloudOutput {
		return fmt.Errorf("%w: managed state did not contain the tracked run's output", harness.ErrStep)
	}
	return nil
}

func cloudPrivate(ctx context.Context, c *sdk.Client, path string) error {
	response, err := c.Do(ctx, http.MethodGet, path, nil)
	if response == nil {
		return fmt.Errorf("read another account's resource: %w", err)
	}
	if response.Status != http.StatusNotFound && response.Status != http.StatusForbidden {
		return fmt.Errorf("%w: account isolation answered %d for the worker resource", harness.ErrStep, response.Status)
	}
	return nil
}

func cloudAPI[T any](ctx context.Context, c *sdk.Client, method, path string, body any, status int) (T, error) {
	var value T
	response, err := c.Do(ctx, method, path, body)
	if response == nil {
		return value, fmt.Errorf("%s %s: %w", method, path, err)
	}
	if response.Status != status {
		return value, fmt.Errorf("%w: %s %s answered %d, want %d", harness.ErrStep, method, path, response.Status, status)
	}
	if err := json.Unmarshal(response.Body, &value); err != nil {
		return value, fmt.Errorf("decode %s %s: %w", method, path, err)
	}
	return value, nil
}
