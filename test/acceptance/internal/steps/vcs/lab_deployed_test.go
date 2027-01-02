package vcs

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cucumber/godog"
	messages "github.com/cucumber/messages/go/v34"
	"github.com/go-chi/chi/v5"

	sourcelab "github.com/weaveplatform/infraweave/internal/vcs/adapters/labrepo"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
)

// appHook is the GitHub App's webhook configuration as GitHub serves it to
// the App's own JWT.
type appHook struct {
	mu       sync.Mutex
	identity string
	config   githubapp.HookConfig
}

func (h *appHook) Identity() string { return h.identity }

func (h *appHook) Get(context.Context) (githubapp.HookConfig, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.config, nil
}

func (h *appHook) Patch(_ context.Context, config githubapp.HookConfig) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.config = config
	return nil
}

// deployedServer models the deployed server's public API the live lab's
// setup reaches: the integration and stack it creates and the stack's
// tracked commit. It keeps each create's body by its path, and refuses
// the stack with stackProblem when that is set.
type deployedServer struct {
	mu           sync.Mutex
	public       string
	created      map[string]map[string]any
	stackProblem string
}

func (d *deployedServer) router() http.Handler {
	r := chi.NewRouter()
	keep := func(r *http.Request) map[string]any {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		d.mu.Lock()
		defer d.mu.Unlock()
		d.created[r.URL.Path] = body
		return body
	}
	r.Post("/api/v1/github-enterprise-integrations", func(w http.ResponseWriter, r *http.Request) {
		keep(r)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"id": "01KLAB0000000000000000000A", "webhookUrl": d.public + "/webhooks/vcs/github_enterprise/01KLAB0000000000000000000A",
			"webhookSecret": "signing-secret",
		})
	})
	r.Post("/api/v1/stacks", func(w http.ResponseWriter, r *http.Request) {
		input, _ := keep(r)["input"].(map[string]any)
		if d.stackProblem != "" {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(d.stackProblem))
			return
		}
		name, _ := input["name"].(string)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"id": strings.ToLower(name)})
	})
	r.Get("/api/v1/stacks/{stack}", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"trackedCommit": map[string]string{"hash": strings.Repeat("a", 40)}})
	})
	return r
}

// deployedLab is a github live lab on a deployed target whose server is
// api, whose App's webhook is hook, parked on parked, and whose leases
// are journalled under journals.
type deployedLab struct {
	s        *liveLabSteps
	api      *deployedServer
	hook     *appHook
	parked   githubapp.HookConfig
	journals string
}

const deployedPublicURL = "https://infraweave.deployed.example.test"

func newDeployedLab(t *testing.T) deployedLab {
	t.Helper()
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const appID = "424242"
	privateKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)})
	key, err := githubapp.DeriveAppKey(appID, privateKey)
	if err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		sourcelab.EnvUser: appID, sourcelab.EnvToken: string(privateKey), sourcelab.EnvNamespace: "lab-organization",
		sourcelab.EnvRepository: "lab-repository", sourcelab.EnvHost: "", sourcelab.EnvCAFile: "", "SEED_TOKEN": "seed-token",
	} {
		t.Setenv(name, value)
	}
	public := deployedPublicURL
	api := &deployedServer{public: public, created: map[string]map[string]any{}}
	srv := httptest.NewServer(api.router())
	t.Cleanup(srv.Close)
	journals := filepath.Join(t.TempDir(), "hooks")
	parked, err := githubapp.ParkingConfig("https://parked.example.test/hook")
	if err != nil {
		t.Fatal(err)
	}
	manifest := &deployment.Manifest{
		VCS: &deployment.VCS{
			PublicURL: public, HookJournals: journals,
			GitHub: &deployment.GitHubApp{Ready: key.Readiness, ParkedURL: parked.URL},
		},
		Platform: &deployment.Platform{PublicURL: public + "/"},
		Workers:  []deployment.WorkerHosting{{Provider: "aws", Pools: []string{"stable", "second"}, Kubeconfig: "/lab/aws/kubeconfig"}},
	}
	w := &harness.World{
		Suite: &harness.Suite{T: t, Deployment: manifest},
		Tags:  []string{"@vcs-provider-integration", "@version-control-provider:github"},
		// The step `the worker pool "pool" is attached pool 1 on the worker
		// pool cloud "aws"` keeps the WorkerPool stable's status.poolID.
		IDs: map[string]string{
			harness.PrefixID: "acc-0123abcd-", harness.SpaceID: "run-space", harness.TopID: "top",
			"pool": "01MADGX7T4YY08P2ZMFZABP5ZY", "pool.kubeconfig": "/lab/aws/kubeconfig",
		},
		Tokens:   map[string]string{"h": "home-token"},
		Servers:  []*harness.Server{{URL: srv.URL}, {URL: srv.URL}},
		Settings: map[string]map[string]any{},
	}
	hook := &appHook{identity: key.Readiness, config: parked}
	s := &liveLabSteps{w: w, pending: map[string]string{}, appHooks: func(id string, encoded []byte) (githubapp.AppHooks, error) {
		if id != appID || string(encoded) != string(privateKey) {
			t.Errorf("the App's hooks were reached as App %s", id)
		}
		return hook, nil
	}}
	return deployedLab{s: s, api: api, hook: hook, parked: parked, journals: journals}
}

func TestUnitHostedProviderStepsNeedNoIngressOnADeployedTarget(t *testing.T) {
	lab := newDeployedLab(t)
	s, w, api, hook, parked, journals, public := lab.s, lab.s.w, lab.api, lab.hook, lab.parked, lab.journals, deployedPublicURL
	ctx, err := s.before(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.setup(ctx, "github", "disabled"); err != nil {
		t.Fatal(err)
	}
	if s.ingress != nil || len(w.Settings) != 0 {
		t.Errorf("a deployed target's setup started a listener (%v) or set the servers' settings %v", s.ingress != nil, w.Settings)
	}
	leases, err := filepath.Glob(filepath.Join(journals, githubapp.JournalPattern))
	if err != nil || len(leases) != 1 {
		t.Fatalf("lease journals under vcs.hookJournals: %v, %v", leases, err)
	}
	if live, _ := hook.Get(ctx); live.URL != public+"/webhooks/vcs/github_enterprise/01KLAB0000000000000000000A" {
		t.Errorf("the App's webhook delivers to %s, not the integration's endpoint under the deployed server's public URL", live.URL)
	}
	integration, _ := api.created["/api/v1/github-enterprise-integrations"]["customInput"].(map[string]any)
	if integration["name"] != "acc-0123abcd-Live lab" || integration["spaceID"] != "run-space" || integration["isDefault"] != false {
		t.Errorf("the integration's input is %v; want a prefixed, non-default integration in the run space", integration)
	}
	stack, _ := api.created["/api/v1/stacks"]["input"].(map[string]any)
	if stack["name"] != "acc-0123abcd-Lab" || stack["space"] != "run-space" || stack["workerPool"] != "01MADGX7T4YY08P2ZMFZABP5ZY" {
		t.Errorf("the stack's input is %v; want a prefixed stack in the run space on attached pool 1's pool ID", stack)
	}
	if s.slug != "acc-0123abcd-lab" || s.tracked != strings.Repeat("a", 40) {
		t.Errorf("the live stack is %q tracking %q", s.slug, s.tracked)
	}
	if _, err := s.after(ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
	if live, _ := hook.Get(ctx); live != parked {
		t.Errorf("after the scenario the App's webhook is %v, not parked", live)
	}
	if _, err := os.Stat(leases[0]); !os.IsNotExist(err) {
		t.Errorf("the restored lease's journal remains: %v", err)
	}
}

func TestUnitADeployedLiveLabsWorkerPoolIsAttachedPoolOneByItsPoolID(t *testing.T) {
	w := harness.StepWorld(t, &harness.Deployed{}, &deployment.Manifest{
		Workers: []deployment.WorkerHosting{{Provider: "aws", Pools: []string{"stable", "second"}, Kubeconfig: "/lab/aws/kubeconfig"}},
	})
	got := (&liveLabSteps{w: w}).pool()
	want := godog.Steps{`the worker pool "pool" is attached pool 1 on the worker pool cloud "aws"`}
	if !slices.Equal(got, want) {
		t.Errorf("the live lab's worker pool on a deployed target is readied by %q, want %q", got, want)
	}
}

func TestUnitARefusedLiveStackNamesTheProblem(t *testing.T) {
	lab := newDeployedLab(t)
	const problem = `{"type":"https://infraweave.dev/problems/validation-failed","status":422,` +
		`"errors":[{"pointer":"/input/workerPool","reason":"not-found","message":"No worker pool \"stable\" that the stack's space reaches."}]}`
	lab.api.stackProblem = problem
	ctx, err := lab.s.before(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	err = lab.s.setup(ctx, "github", "disabled")
	if !errors.Is(err, harness.ErrStep) || !strings.Contains(err.Error(), "422") || !strings.Contains(err.Error(), problem) {
		t.Errorf("a refused live stack: %v; want its status and problem body", err)
	}
	if _, err := lab.s.after(ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestUnitADeployedLiveLabNeedsItsServersPublicURLAndAnAttachedPool(t *testing.T) {
	const public = "https://infraweave.deployed.example.test"
	world := func(m *deployment.Manifest) *liveLabSteps {
		return &liveLabSteps{w: &harness.World{
			Suite: &harness.Suite{T: t, Deployment: m}, Tags: []string{"@vcs-provider-integration"},
			IDs: map[string]string{}, Settings: map[string]map[string]any{},
		}}
	}
	foreign := world(&deployment.Manifest{VCS: &deployment.VCS{PublicURL: public}, Platform: &deployment.Platform{PublicURL: "https://elsewhere.example.test"}})
	if _, err := foreign.before(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "the public URL is the deployed server's") {
		t.Errorf("a vcs public URL that is not the deployed server's: %v", err)
	}
	unplatformed := world(&deployment.Manifest{VCS: &deployment.VCS{PublicURL: public}})
	if _, err := unplatformed.before(t.Context(), nil); err == nil {
		t.Error("a deployed target's live lab started without the manifest's platform")
	}
	poolless := world(&deployment.Manifest{VCS: &deployment.VCS{PublicURL: public}, Platform: &deployment.Platform{PublicURL: public}})
	if _, err := poolless.before(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if err := poolless.setup(t.Context(), "gitlab", "disabled"); err == nil || !strings.Contains(err.Error(), "attached worker pool") {
		t.Errorf("a deployed target's live lab without an attached pool: %v", err)
	}
	unattached := world(&deployment.Manifest{
		VCS: &deployment.VCS{PublicURL: public}, Platform: &deployment.Platform{PublicURL: public},
		Workers: []deployment.WorkerHosting{{Provider: "aws", Pools: []string{"stable"}}},
	})
	if _, err := unattached.before(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if err := unattached.setup(t.Context(), "gitlab", "disabled"); err == nil || !strings.Contains(err.Error(), "attached worker pool") {
		t.Errorf("a deployed target's live lab whose pool step kept no pool ID: %v", err)
	}
	if err := world(nil).setup(t.Context(), "gitlab", "disabled"); err == nil || !strings.Contains(err.Error(), "vcs section") {
		t.Errorf("a live lab without the manifest's vcs section: %v", err)
	}
}

func TestUnitAPushHoldsTheWorkersReportsOnlyForAScenarioThatSeesItsCheckPending(t *testing.T) {
	const public = "https://infraweave.deployed.example.test"
	manifest := &deployment.Manifest{VCS: &deployment.VCS{PublicURL: public}, Platform: &deployment.Platform{PublicURL: public}}
	for steps, holds := range map[string]bool{
		`the live lab pushes a "TRACKED" commit|the live native check for run "tracked" is pending before its worker reports`:     true,
		`the live lab pushes a "TRACKED" commit|the live native check for run "tracked" reaches success in its original resource`: false,
	} {
		scenario := &messages.Pickle{}
		for text := range strings.SplitSeq(steps, "|") {
			scenario.Steps = append(scenario.Steps, &messages.PickleStep{Text: text})
		}
		s := &liveLabSteps{w: &harness.World{
			Suite: &harness.Suite{T: t, Deployment: manifest}, Tags: []string{"@vcs-provider-integration"},
			IDs: map[string]string{}, Settings: map[string]map[string]any{},
		}}
		if _, err := s.before(t.Context(), scenario); err != nil {
			t.Fatal(err)
		}
		if err := s.hold(); s.holds != holds || (err != nil) != holds {
			t.Errorf("steps %q: holds %v, hold without a relay: %v", steps, s.holds, err)
		}
	}
}
