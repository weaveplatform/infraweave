package cloudplatform

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/internal/platform/labcoverage"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func TestUnitWorkerHostOffboardsAPartiallyCreatedTenantBeforeDestroy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the cloud worker runner uses a POSIX tunnel process")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	owner := journal.NewOwner()
	bucket := &fixtureStateBucket{objects: make(map[string]fixtureStateObject)}
	s3 := httptest.NewServer(bucket)
	t.Cleanup(s3.Close)
	store, err := runstate.Open(ctx, testStateSettings(t, t.TempDir(), s3.URL))
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.Run(owner)
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	selected, err := catalog.Suite("workers-aws")
	if err != nil {
		t.Fatal(err)
	}
	cloud := selected.PlatformCloud()
	dir, repo := t.TempDir(), t.TempDir()
	r := platform.Run{Owner: owner, Suite: selected, Platform: selected.Platform, Directory: dir}
	secrets, err := onboard.NewFixtureSecrets()
	if err != nil {
		t.Fatal(err)
	}
	public, ca, roots, tenant := servePartialWorkerTenant(t, owner, secrets, "")
	objectStore := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != deps.ObjectStoreReady {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(objectStore.Close)
	local := dockerservices.New(dockerservices.Settings{}, repo)
	local.Environ = func() []string { return []string{"DOCKER_HOST=unix:///fixture/docker.sock"} }
	services := &runnerServicesCommands{directory: filepath.Join(dir, "runner-services"), owner: owner}
	services.output = dockerservices.Services{
		Schema: 1, Owner: owner, Suite: selected.Name,
		Postgres:    deployment.DeployedPostgres{Container: strings.Repeat("a", 64)},
		ObjectStore: deployment.DeployedObjectStore{Container: strings.Repeat("b", 64), Endpoint: objectStore.URL},
		Gitea:       deployment.DeployedGitea{Container: strings.Repeat("c", 64), URL: public.URL, CAFile: ca},
		Dex:         &deployment.DeployedDex{Container: strings.Repeat("d", 64), Endpoint: public.URL, Issuer: testQuickTunnelIssuer, CAFile: ca},
	}
	local.Runner = services
	dex, err := openRunnerDex(ctx, local, r, testQuickTunnelExecutable(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 15*time.Second)
		defer cancel()
		if err := dex.Close(cleanup); err != nil {
			t.Error(err)
		}
	})
	host := &WorkerHost{RunnerDex: dex, cloud: cloud, owner: owner, config: onboard.Config{
		Platform: onboard.Platform{Issuer: dex.Issuer}, Secrets: secrets, RootCAs: roots, IssuerDialAddress: public.Listener.Addr().String(),
	}}
	stateKey := runstate.Prefix + owner + "/" + cloud + "/" + string(Host) + "/" + terraform.StateFile
	runner := &fixtureTerraform{t: t, owner: owner, stateKey: stateKey, outputs: map[string]string{
		stageOutput(Host): fmt.Sprintf(`{"schema":1,"owner":%q,"batch":%q,"kind":"platform","provider":%q,"public_url":%q,"idp":{"issuer":%q}}`,
			owner, selected.Name, cloud, public.URL, dex.Issuer),
		"inventory": `[]`,
	}}
	runner.apply = func() error { bucket.saveState(stateKey); return nil }
	runner.beforeDestroy = func(string) error {
		current, _, err := state.LoadJournal(ctx)
		if err != nil {
			return fmt.Errorf("read the journal before host destroy: %w", err)
		}
		if !current.Clouds[cloud].Offboarded || !tenant.deleted.Load() {
			return fmt.Errorf("Terraform destroy started without tenant removal and its journal checkpoint")
		}
		return nil
	}
	stages := WorkerStages{
		State: state, Repository: repo, Directory: dir, Revision: strings.Repeat("a", 40),
		Terraform: "terraform", Runner: runner, Redactor: &evidence.Redactor{},
	}
	input := Inputs{ClusterRequest: ClusterRequest{Name: "fixture-workers", Mode: "create"}}
	if err := stages.Begin(ctx, owner, selected, map[string]Inputs{cloud: input}); err != nil {
		t.Fatal(err)
	}
	image := "ghcr.io/weaveplatform/infraweave@sha256:" + strings.Repeat("b", 64)
	if err := stages.provisionHost(ctx, r, host, image, input.Platform); err == nil || !strings.Contains(err.Error(), "break-glass sign-in answered 503") {
		t.Fatalf("host did not reach partial onboarding after runner readiness: %v", err)
	}
	if host.Manifest.Services == nil || host.Manifest.Services.Dex == nil || host.Manifest.Services.Dex.Issuer != dex.Issuer || host.Manifest.DeployedOn != r.Platform ||
		!services.applied || !tenant.created.Load() || tenant.deleted.Load() {
		t.Fatal("onboarding failed without an attached issuer or the expected partial tenant")
	}
	current, _, err := state.LoadJournal(ctx)
	if err != nil || current.Clouds[cloud].Stages[string(Host)] != "applied" {
		t.Fatalf("failed onboarding lost the applied host: %v", err)
	}
	entry := current.Clouds[cloud]
	var partial onboard.Record
	if err := json.Unmarshal(entry.Onboarding, &partial); err != nil || len(partial.Organizations) != 1 ||
		partial.Organizations[0].ID != partialWorkerOrgID || partial.Organizations[0].Enabled || bytes.Contains(entry.Onboarding, []byte(secrets.OperatorSecret)) {
		t.Fatalf("expected only the private journal identifiers of the partial tenant: %v", err)
	}
	if err := host.Offboard(ctx, "other-cloud", entry); !errors.Is(err, ErrStage) || tenant.deleted.Load() {
		t.Fatalf("tenant offboarding accepted a different cloud: %v", err)
	}
	providers := map[string]ReadbackProvider{cloud: &fakeReadback{}}
	replacement := stages
	replacement.Directory = t.TempDir()
	denied, err := replacement.Down(ctx, WorkerCleanup{Providers: providers})
	if err == nil || !strings.Contains(err.Error(), "untrusted certificate") || strings.Contains(err.Error(), secrets.OperatorSecret) ||
		denied.Passed || tenant.deleted.Load() || runner.destroys != 0 {
		t.Fatalf("cold recovery did not preserve the host when TLS verification failed: %+v, %v", denied, err)
	}
	current, _, err = state.LoadJournal(ctx)
	if err != nil || current.Clouds[cloud].Offboarded || current.TeardownVerified {
		t.Fatalf("failed offboarding changed the cleanup checkpoint: %v", err)
	}
	verifyOffboard := runner.beforeDestroy
	runner.beforeDestroy = func(path string) error {
		if err := verifyOffboard(path); err != nil {
			return err
		}
		return &command.ExitError{Code: 1}
	}
	result, err := stages.Down(ctx, WorkerCleanup{Offboard: host.Offboard, Providers: providers})
	if !errors.Is(err, terraform.ErrFailed) || result.Passed || runner.destroys != 0 || !tenant.deleted.Load() || tenant.readsAfterDelete.Load() != 1 {
		t.Fatalf("expected the host destroy to fail after verifying offboarding: %+v, %v", result, err)
	}
	current, _, err = state.LoadJournal(ctx)
	if err != nil || !current.Clouds[cloud].Offboarded || current.TeardownVerified {
		t.Fatalf("failed Terraform destroy lost the recorded offboarding: %v", err)
	}
	if err := host.Close(ctx); err != nil || services.applied {
		t.Fatalf("the original runner did not remove its Dex services: %v", err)
	}
	public.Close()
	resumed, err := store.Run(owner)
	if err != nil {
		t.Fatal(err)
	}
	stages.State, stages.Directory = resumed, t.TempDir()
	runner.beforeDestroy = verifyOffboard
	result, err = stages.Down(ctx, WorkerCleanup{Providers: providers})
	if err != nil || !result.Passed || runner.destroys != 1 {
		t.Fatalf("the replacement runner did not finish host teardown without the public API: %+v, %v", result, err)
	}
	if _, _, err := resumed.LoadJournal(ctx); !errors.Is(err, runstate.ErrMissing) {
		t.Fatalf("verified teardown retained the private journal: %v", err)
	}
}

const partialWorkerOrgID = "01ARZ3NDEKTSV4RRFFQ69G5FAV"

type partialWorkerTenant struct {
	created, deleted atomic.Bool
	readsAfterDelete atomic.Int32
	coverageReads    atomic.Int32
}

func servePartialWorkerTenant(t *testing.T, owner string, secrets onboard.Secrets, coverageArchive string) (*httptest.Server, string, *x509.CertPool, *partialWorkerTenant) {
	t.Helper()
	const operatorToken = "fixture-operator-token"
	state := &partialWorkerTenant{}
	org := onboard.OrganizationSlug(owner)
	organization := fmt.Sprintf(`{"id":%q,"slug":%q,"name":%q}`, partialWorkerOrgID, org, "infraweave lab "+org)
	routes := chi.NewRouter()
	routes.Get("/api/healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	routes.Get("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"issuer":%q}`, testQuickTunnelIssuer)
	})
	routes.Post("/api/v1/auth/token", func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			ID     string `json:"id"`
			Secret string `json:"secret"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.ID != secrets.OperatorID || request.Secret != secrets.OperatorSecret {
			http.Error(w, "unknown operator", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jwt":%q}`, operatorToken)
	})
	if coverageArchive != "" {
		routes.Get(labcoverage.ServerPath, func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+operatorToken || state.deleted.Load() {
				http.Error(w, "coverage requires the operator before offboarding", http.StatusForbidden)
				return
			}
			state.coverageReads.Add(1)
			w.Header().Set("Content-Type", labcoverage.ContentType)
			_, _ = io.WriteString(w, coverageArchive)
		})
	}
	routes.Route("/operator/v1/organizations", func(api chi.Router) {
		api.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer "+operatorToken {
					http.Error(w, "operator token is required", http.StatusUnauthorized)
					return
				}
				next.ServeHTTP(w, r)
			})
		})
		api.Post("/", func(w http.ResponseWriter, r *http.Request) {
			var body struct {
				Slug string `json:"slug"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Slug != org || state.created.Swap(true) {
				http.Error(w, "unexpected tenant", http.StatusConflict)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, organization)
		})
		api.Get("/"+org, func(w http.ResponseWriter, r *http.Request) {
			if state.deleted.Load() {
				state.readsAfterDelete.Add(1)
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, organization)
		})
		api.Delete("/"+org, func(w http.ResponseWriter, _ *http.Request) {
			state.deleted.Store(true)
			w.WriteHeader(http.StatusNoContent)
		})
	})
	routes.Post("/admin-login/"+org, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) })
	dir := filepath.Join(t.TempDir(), "public-tls")
	if err := pki.IssueDeployed(dir, strings.TrimPrefix(testQuickTunnelIssuer, "https://")); err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(dir, pki.DexCA)
	pem, err := repofiles.Read(t, ca)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(pem) {
		t.Fatal("invalid public issuer fixture CA")
	}
	keys, err := tls.LoadX509KeyPair(filepath.Join(dir, "dex-cert.pem"), filepath.Join(dir, pki.DexKey))
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(routes)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{keys}, MinVersion: tls.VersionTLS12}
	server.StartTLS()
	t.Cleanup(server.Close)
	return server, ca, roots, state
}

type runnerServicesCommands struct {
	directory, owner string
	output           dockerservices.Services
	applied          bool
}

func (r *runnerServicesCommands) Start(spec command.Spec) (command.Process, error) {
	err := r.run(spec)
	done := make(chan struct{})
	close(done)
	return fixtureProcess{done: done, err: err}, nil
}

func (r *runnerServicesCommands) run(spec command.Spec) error {
	if spec.Path == "docker" {
		switch spec.Args[0] {
		case "exec", "ps", "volume", "network":
			return nil
		}
	}
	if spec.Path != "terraform" || !strings.HasPrefix(spec.Args[0], "-chdir=") {
		return fmt.Errorf("unexpected runner services command %s %v", spec.Path, spec.Args)
	}
	switch spec.Args[1] {
	case "init":
		return nil
	case "plan":
		return os.WriteFile(filepath.Join(r.directory, terraform.PlanFile), []byte("local services plan"), 0o600)
	case "apply":
		r.applied = true
		return os.WriteFile(filepath.Join(r.directory, terraform.StateFile), []byte(`{}`), 0o600)
	case "output":
		return json.NewEncoder(spec.Stdout).Encode(r.output)
	case "state":
		if !r.applied {
			return nil
		}
		_, err := io.WriteString(spec.Stdout, "docker_network.lab\n")
		return err
	case "show":
		_, err := fmt.Fprintf(spec.Stdout, `{"values":{"root_module":{"resources":[{"mode":"managed","type":"docker_network",`+
			`"values":{"labels":[{"label":%q,"value":%q}]}}]}}}`, journal.OwnerLabel, r.owner)
		return err
	case "destroy":
		r.applied = false
		return nil
	}
	return fmt.Errorf("unexpected runner Terraform command %v", spec.Args)
}

func TestUnitWorkerLifecycleRecoversHostProvisioningFailures(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the cloud worker runner uses a POSIX tunnel process")
	}
	t.Run("interrupted apply on original runner", func(t *testing.T) { verifyHostProvisionRecovery(t, false, false) })
	t.Run("interrupted apply on replacement runner", func(t *testing.T) { verifyHostProvisionRecovery(t, true, false) })
	t.Run("mismatched Dex issuer after apply", func(t *testing.T) { verifyHostProvisionRecovery(t, true, true) })
}

func verifyHostProvisionRecovery(t *testing.T, replaceRunner, wrongIssuer bool) {
	t.Helper()
	const (
		cloud  = "aws"
		keyARN = "arn:aws:kms:eu-north-1:123456789012:key/00000000-0000-4000-8000-000000000001"
	)
	ctx := t.Context()
	owner := journal.NewOwner()
	bucket := &fixtureStateBucket{objects: make(map[string]fixtureStateObject)}
	server := httptest.NewServer(bucket)
	t.Cleanup(server.Close)
	settings := testStateSettings(t, t.TempDir(), server.URL)
	store, err := runstate.Open(ctx, settings)
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.Run(owner)
	if err != nil {
		t.Fatal(err)
	}
	root, err := state.Root(cloud, string(Host))
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	selected, err := catalog.Suite("workers-aws")
	if err != nil {
		t.Fatal(err)
	}
	image := "ghcr.io/weaveplatform/infraweave@sha256:" + strings.Repeat("b", 64)
	launch := platform.Run{
		Owner: owner, Suite: selected, Platform: selected.Platform, Directory: t.TempDir(), Revision: strings.Repeat("a", 40),
	}
	stages := WorkerStages{
		State: state, Directory: launch.Directory, Repository: t.TempDir(),
		Revision: launch.Revision, Terraform: "terraform", Redactor: &evidence.Redactor{}, RuntimeCoverage: true,
	}
	input := Inputs{
		Identifiers:    map[string]string{"account_id": "123456789012", "region": "eu-north-1"},
		ClusterRequest: ClusterRequest{Name: "test-cluster", Mode: "create"},
		Platform: Variables{
			"domain_name":     json.RawMessage(`"old.example.test"`),
			"route53_zone_id": json.RawMessage(`"test-zone"`),
		},
	}
	stateKey := runstate.Prefix + owner + "/" + cloud + "/" + string(Host) + "/" + terraform.StateFile
	var credential runstate.HostCredential
	fake := &fixtureTerraform{t: t, revision: launch.Revision, stateKey: stateKey, keyARN: keyARN, owner: owner, apply: func() error {
		current, _, err := state.LoadJournal(ctx)
		if err != nil || current.State == nil || *current.State != state.Location() || current.Clouds[cloud].Stages[string(Host)] != "applying" {
			t.Fatalf("host apply began without its durable checkpoint: %v", err)
		}
		credential = assertHostApplyInputs(ctx, t, root, testQuickTunnelIssuer, image)
		bucket.saveState(stateKey)
		if wrongIssuer {
			return nil
		}
		return &command.ExitError{Code: 1}
	}}
	wantFailure, wantStage := terraform.ErrFailed, "applying"
	if wrongIssuer {
		wantFailure, wantStage = ErrStage, "applied"
		fake.outputs = map[string]string{
			stageOutput(Host): fmt.Sprintf(`{"schema":1,"owner":%q,"batch":%q,"kind":"platform","provider":%q,`+
				`"public_url":"https://platform.example.test","idp":{"issuer":"https://other-issuer.example.test"}}`, owner, selected.Name, cloud),
			"inventory": `[]`,
		}
	}
	stages.Runner = fake
	provider := &recoveryWorkerProvider{fakeReadback: fakeReadback{found: []string{keyARN}, states: map[string]DeletionState{keyARN: Scheduled}}}
	platformSettings := Settings{
		Repository: stages.Repository, State: settings, Runner: fake, Providers: map[string]WorkerProvider{cloud: provider},
		Local: dockerservices.New(dockerservices.Settings{}, stages.Repository),
	}
	platformSettings.Local.Runner = fake
	p := New(platformSettings)
	p.current = &workerRun{
		owner: owner, suite: selected, stages: stages, inputs: map[string]Inputs{cloud: input},
		release: Release{moduleRevision: launch.Revision, image: image},
	}
	tunnelExecutable := testQuickTunnelExecutable(t)
	p.installTunnel = func(ctx context.Context, destination string) error {
		tool := func(context.Context, string) (string, func(context.Context) error, error) {
			return tunnelExecutable, nil, nil
		}
		return tunnel.Install(ctx, tool, "linux", runtime.GOARCH, destination)
	}
	receipt, err := p.Up(ctx, launch)
	host := p.current.host
	if host != nil {
		t.Cleanup(func() {
			if err := host.Close(t.Context()); err != nil {
				t.Error(err)
			}
		})
	}
	if !errors.Is(err, wantFailure) || receipt.Owner != owner || host == nil || strings.Contains(err.Error(), credential.Secret) ||
		host.config.Platform.PublicURL != "" || len(input.Platform) != 2 || host.config.Secrets.OperatorID != credential.ID ||
		host.config.Secrets.OperatorSecret != credential.Secret {
		t.Fatalf("failed host provisioning returned an unexpected result: %v", err)
	}
	if wrongIssuer && !strings.Contains(err.Error(), "must name this run's Dex issuer") {
		t.Fatalf("platform did not reject the mismatched issuer: %v", err)
	}
	checkpoint, _, err := state.LoadJournal(ctx)
	if err != nil || checkpoint.Clouds[cloud].Stages[string(Host)] != wantStage || len(checkpoint.Clouds[cloud].Platform) != 0 {
		t.Fatalf("invalid platform output was recorded or the apply could not be recovered: %v", err)
	}
	if got, err := tunnel.ReadURL(host.tunnel); err != nil || got != testQuickTunnelIssuer {
		t.Fatalf("failed apply lost its runner before teardown: %v", err)
	}
	if _, err := p.Attach(ctx, receipt); !errors.Is(err, ErrStage) {
		t.Fatalf("partially applied host became attachable: %v", err)
	}

	cleaner, recovery := p, launch
	if replaceRunner {
		if err := host.Close(ctx); err != nil {
			t.Fatal(err)
		}
		cleaner = New(platformSettings)
		recovery.Directory = t.TempDir()
		if err := cleaner.RecoverReceipt(ctx, owner, recovery.Directory); err != nil {
			t.Fatal(err)
		}
	}
	fake.beforeDestroy = func(string) error {
		current, _, err := state.LoadJournal(ctx)
		if err != nil || len(current.Clouds[cloud].PlatformInventory) != 1 {
			t.Fatalf("destroy started without recording the partial apply's key: %v", err)
		}
		return nil
	}
	fake.revision = strings.Repeat("b", 40)
	if _, err := cleaner.Down(ctx, recovery); !errors.Is(err, ErrStage) || fake.destroys != 0 {
		t.Fatalf("recovery accepted a different Terraform checkout: %v", err)
	}
	fake.revision = launch.Revision
	result, err := cleaner.Down(ctx, recovery)
	if err != nil || !result.Passed || !result.PrivateInputsRemoved || fake.destroys != 1 || !slices.Equal(provider.checked, []string{keyARN}) {
		t.Fatalf("cleanup did not verify deletion of the recovered host key: %+v, %v", result, err)
	}
	for _, name := range []string{"clouds", "runner-services", "cloudflared"} {
		if _, err := os.Lstat(filepath.Join(recovery.Directory, name)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("verified cleanup retained %s: %v", name, err)
		}
	}
	if retry, err := cleaner.Down(ctx, recovery); err != nil || !retry.Passed || len(retry.Clouds) != 1 || fake.destroys != 1 {
		t.Fatalf("cleanup retry lost evidence or reran Terraform: %+v, %v", retry, err)
	}
	deleted := bucket.deletions()
	if len(deleted) != 4 || deleted[len(deleted)-1] != runstate.Prefix+owner+"/"+journal.File {
		t.Fatalf("incomplete retirement of recovery data: %v", deleted)
	}
	_, _, err = state.LoadJournal(ctx)
	if !errors.Is(err, runstate.ErrMissing) {
		t.Fatalf("verified cleanup retained the private journal: %v", err)
	}
	proof, err := repofiles.Read(t, filepath.Join(recovery.Directory, evidence.Directory, "cloud-readback.json"))
	if err != nil || !bytes.Contains(proof, []byte("[account_id]")) ||
		bytes.Contains(proof, []byte("123456789012")) || bytes.Contains(proof, []byte(credential.Secret)) {
		t.Fatalf("missing or unsafe host deletion evidence: %v", err)
	}
}

func assertHostApplyInputs(ctx context.Context, t *testing.T, root runstate.Root, issuer, image string) runstate.HostCredential {
	t.Helper()
	credential, err := root.LoadHostCredential(ctx)
	if err != nil || credential.ID == "" || credential.Secret == "" {
		t.Fatalf("operator credential was not checkpointed before Host apply: %v", err)
	}
	raw, err := root.LoadInputs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var inputs Variables
	if err := json.Unmarshal(raw, &inputs); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte(credential.Secret))
	if string(inputs["oidc_issuer"]) != `"`+issuer+`"` || string(inputs["image"]) != `"`+image+`"` ||
		!bytes.Contains(inputs["operator_keys"], []byte(hex.EncodeToString(hash[:]))) ||
		bytes.Contains(raw, []byte(credential.Secret)) || inputs["domain_name"] != nil || inputs["route53_zone_id"] != nil {
		t.Fatal("host inputs did not pin the issuer, image and operator hash without the legacy DNS or private credential")
	}
	return credential
}
