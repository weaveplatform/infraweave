package dockerservices_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
	"github.com/weaveplatform/infraweave/test/lab/suite"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func suiteNamed(t *testing.T, name string) suite.Suite {
	t.Helper()
	c, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.Suite(name)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func newRun(t *testing.T) (platform.Run, *bytes.Buffer) {
	t.Helper()
	var progress bytes.Buffer
	return platform.Run{
		Suite: suiteNamed(t, "policies"), Platform: suite.PlatformDockerServices, Directory: t.TempDir(),
		Owner: journal.NewOwner(), Progress: evidence.NewProgress(&progress, &evidence.Redactor{}),
	}, &progress
}

// up brings the services up on h for a new run, failing the test unless
// it succeeds.
func up(t *testing.T, h *host, p *dockerservices.Platform) platform.Run {
	t.Helper()
	r, _ := newRun(t)
	if h.services == nil {
		h.services = &services{answers: []string{"200"}}
	}
	j, err := p.Up(t.Context(), r)
	if err != nil || j.Owner != r.Owner {
		t.Fatalf("Up = %+v, %v", j, err)
	}
	return r
}

func TestUnitPreflightNamesTheMissingPrerequisiteBeforeAnythingIsApplied(t *testing.T) {
	optional := suiteNamed(t, "policies")
	optional.Optional = []string{"bitbucketdc"}
	for name, tc := range map[string]struct {
		change func(*host, *dockerservices.Platform, *platform.Run)
		want   string
	}{
		"no Docker CLI":         {func(h *host, _ *dockerservices.Platform, _ *platform.Run) { h.noDocker = true }, "Docker: docker cannot reach a daemon"},
		"no Docker daemon":      {func(h *host, _ *dockerservices.Platform, _ *platform.Run) { h.dockerDown = true }, "Docker: docker cannot reach a daemon"},
		"no Terraform":          {func(h *host, _ *dockerservices.Platform, _ *platform.Run) { h.noTerraform = true }, "Terraform " + deps.Terraform.Version + ", the release test/deps/tools.go pins"},
		"another Terraform":     {func(h *host, _ *dockerservices.Platform, _ *platform.Run) { h.version = "1.2.3" }, "terraform is 1.2.3"},
		"an unstable Terraform": {func(h *host, _ *dockerservices.Platform, _ *platform.Run) { h.version = "1.18.0-beta1" }, "official stable release"},
		"no services root":      {func(_ *host, p *dockerservices.Platform, _ *platform.Run) { p.Root = t.TempDir() }, "the services root"},
		"an optional provider":  {func(_ *host, _ *dockerservices.Platform, r *platform.Run) { r.Suite = optional }, "nothing on platform dockerservices is optional"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHost(t)
			p := h.platform(root(t))
			r, _ := newRun(t)
			tc.change(h, p, &r)
			pre, err := p.Preflight(t.Context(), r)
			if !errors.Is(err, dockerservices.ErrPrerequisite) || !strings.Contains(err.Error(), tc.want) || pre.TerraformVersion != "" {
				t.Errorf("Preflight = %+v, %v; want %q", pre, err, tc.want)
			}
			if h.ran("terraform init") || h.ran("terraform apply") {
				t.Errorf("preflight applied: %v", h.verbs())
			}
		})
	}
}

func TestUnitPreflightReturnsThePinnedTerraform(t *testing.T) {
	h := newHost(t)
	r, _ := newRun(t)
	pre, err := h.platform(root(t)).Preflight(t.Context(), r)
	if err != nil || pre.TerraformVersion != deps.Terraform.Version {
		t.Errorf("Preflight = %+v, %v", pre, err)
	}
}

func TestUnitManifestIncludesDexWhenTerraformSuppliesIt(t *testing.T) {
	dex := &deployment.DeployedDex{
		Container: strings.Repeat("d", 64), Endpoint: "https://127.0.0.1:5556",
		Issuer: "https://dex.example.test/dex", CAFile: filepath.Join(t.TempDir(), "dex-ca.pem"),
	}
	manifest := dockerservices.Manifest(dockerservices.Services{Dex: dex}, suite.PlatformDockerServices)
	if got := manifest.Services.Dex; got == nil || *got != *dex {
		t.Fatalf("manifest Dex = %+v, want %+v", got, dex)
	}
}

func TestUnitWorkerDexWaitsForTheConfiguredReadinessEndpoints(t *testing.T) {
	const (
		publicIssuer = "https://issuer.example.invalid"
		publicHost   = "https://platform.example.invalid"
		clientSecret = "issued-to-the-worker-suite"
		userPassword = "the-worker-fixture-password"
	)
	for _, tc := range []struct {
		name, reportedIssuer, problem string
		missingCredentials            bool
	}{
		{name: "ready", reportedIssuer: publicIssuer},
		{name: "wrong issuer in Terraform output", reportedIssuer: "https://another-issuer.example.invalid", problem: "must report its configured issuer"},
		{name: "missing Dex credentials", missingCredentials: true, problem: "missing Dex client or test user credentials"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHost(t)
			h.dexIssuer = tc.reportedIssuer
			h.services = &services{answers: []string{"redirect", "200"}, discoveredIssuer: publicIssuer}
			p := h.platform(root(t))
			r, _ := newRun(t)
			r.Suite = suiteNamed(t, "workers-aws")
			r.Platform = r.Suite.Platform
			redactor := &evidence.Redactor{}
			fixture := dockerservices.DexFixture{
				Issuer: publicIssuer, PlatformOrigin: publicHost, Redactor: redactor,
				Secrets: onboard.Secrets{ClientID: "worker-client", ClientSecret: clientSecret, UserEmail: "lab@example.invalid", UserPassword: userPassword},
			}
			if tc.missingCredentials {
				fixture.Secrets.ClientSecret = ""
			}
			j, err := p.UpWithDex(t.Context(), r, fixture)
			if j.Owner != r.Owner {
				t.Fatalf("missing runner-services receipt: %+v, %v", j, err)
			}
			if tc.problem != "" {
				if err == nil || !strings.Contains(err.Error(), tc.problem) || h.ran("terraform apply") == tc.missingCredentials {
					t.Fatalf("worker Dex setup did not refuse %q as expected: %v", tc.problem, err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				manifest, err := p.Attach(t.Context(), j)
				if err != nil || manifest.Services == nil || manifest.Services.Dex == nil || manifest.Services.Dex.Issuer != publicIssuer ||
					manifest.Platform != nil {
					t.Fatalf("worker Dex must attach its runner services and public issuer: %+v, %v", manifest, err)
				}
				counts := h.services.counts()
				if counts[deps.ObjectStoreReady] != 2 || counts["/api/healthz"] != 2 || counts["/.well-known/openid-configuration"] != 2 ||
					counts["/unrelated-health"] != 0 {
					t.Fatalf("services must become ready on their configured endpoints: %v", counts)
				}
			}
			if !tc.missingCredentials {
				dex, ok := h.variables["dex"].(map[string]any)
				if !ok || dex["issuer"] != publicIssuer || dex["image"] != deps.ImageDex {
					t.Fatal("Terraform did not receive the fixture's issuer and pinned Dex image")
				}
				config, ok := dex["config_file"].(string)
				if !ok {
					t.Fatal("Terraform did not receive the private Dex config path")
				}
				raw, err := repofiles.Read(t, config)
				if err != nil || !bytes.Contains(raw, []byte(publicHost+"/auth/oidc/callback")) ||
					!bytes.Contains(raw, []byte(clientSecret)) || bytes.Contains(raw, []byte(userPassword)) ||
					strings.Contains(redactor.Scrub(clientSecret+" "+userPassword), clientSecret) || strings.Contains(redactor.Scrub(userPassword), userPassword) {
					t.Fatalf("the Dex config and redactor did not handle the fixture credentials: %v", err)
				}
			}
			cleanup, err := p.Down(t.Context(), r)
			if err != nil || !cleanup.Passed || !cleanup.PrivateInputsRemoved {
				t.Fatalf("runner services were not cleaned up: %+v, %v", cleanup, err)
			}
			config := filepath.Join(r.Directory, dockerservices.PKIDirectory, "dex-config.json")
			if _, err := os.Stat(config); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("private Dex config remains after teardown: %v", err)
			}
		})
	}
}

func TestUnitUpWritesTheManifestTestDepsDecodes(t *testing.T) {
	h := newHost(t)
	p := h.platform(root(t))
	r := up(t, h, p)
	var j journal.Deployment
	readJSON(t, filepath.Join(r.Directory, journal.File), &j)
	if j.Schema != journal.Schema || j.Owner != r.Owner || j.Suite != "policies" || j.Terraform != "terraform" || j.Kind != "" {
		t.Errorf("deployment.json = %+v", j)
	}
	want := map[string]any{
		"owner": r.Owner, "batch": "policies", "pki_directory": filepath.Join(r.Directory, dockerservices.PKIDirectory),
		"kubernetes_enabled": false, "postgres_image": deps.ImagePostgres, "objectstore_image": deps.ImageObjectStore,
		"gitea_image": deps.ImageGitea, "k3s_image": deps.ImageK3s,
	}
	if len(h.variables) != len(want) {
		t.Errorf("variables %v", h.variables)
	}
	for k, v := range want {
		if h.variables[k] != v {
			t.Errorf("variable %s = %v, want %v", k, h.variables[k], v)
		}
	}
	d, err := p.Attach(t.Context(), j)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "acceptance.json")
	if err := deployment.WriteDeployment(file, &d); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	var fixture any
	readJSON(t, file, &got)
	readJSON(t, "test/lab/deployment/testdata/deployment-services.json", &fixture)
	if got["deployedOn"] != string(suite.PlatformDockerServices) {
		t.Errorf("deployedOn = %v", got["deployedOn"])
	}
	delete(got, "deployedOn")
	if !reflectShape(got, fixture) {
		t.Errorf("manifest %v has another shape than the services fixture %v", got, fixture)
	}
	if d.Owner != r.Owner || d.Suite != "policies" || d.Services.Gitea.CAFile != filepath.Join(r.Directory, "pki", pki.CA) {
		t.Errorf("manifest %+v", d)
	}
	var ready struct {
		Passed    bool              `json:"passed"`
		Resources journal.Resources `json:"resources"`
	}
	readJSON(t, filepath.Join(r.Directory, dockerservices.ReadinessFile), &ready)
	if !ready.Passed || len(ready.Resources.Containers) != 3 || len(ready.Resources.Networks) != 1 {
		t.Errorf("readiness.json = %+v", ready)
	}
	for _, file := range []string{journal.File, terraform.VariablesFile, dockerservices.ReadinessFile, dockerservices.BootstrapLog} {
		info, err := os.Stat(filepath.Join(r.Directory, file))
		if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
			t.Errorf("%s: %v, %v", file, info, err)
		}
	}
	if !h.ran("docker exec") {
		t.Errorf("Gitea's administrator was not created: %v", h.verbs())
	}
}

// reflectShape reports whether a and b have the same keys at every level.
func reflectShape(a, b any) bool {
	am, aok := a.(map[string]any)
	bm, bok := b.(map[string]any)
	if aok != bok {
		return false
	}
	if !aok {
		return true
	}
	if len(am) != len(bm) {
		return false
	}
	for k, v := range am {
		w, ok := bm[k]
		if !ok || !reflectShape(v, w) {
			return false
		}
	}
	return true
}

func TestUnitAttachHandsOverOnlyWhatUpProvisioned(t *testing.T) {
	h := newHost(t)
	if _, err := h.platform(root(t)).Attach(t.Context(), journal.Deployment{Owner: journal.NewOwner()}); !errors.Is(err, dockerservices.ErrNotUp) {
		t.Errorf("Attach = %v", err)
	}
}

func TestUnitAnExistingJournalIsNeverAdopted(t *testing.T) {
	h := newHost(t)
	p := h.platform(root(t))
	r, _ := newRun(t)
	other := journal.Deployment{Schema: journal.Schema, Owner: journal.NewOwner(), Suite: "policies", Terraform: "terraform"}
	if err := journal.Write(r.Directory, &other); err != nil {
		t.Fatal(err)
	}
	j, err := p.Up(t.Context(), r)
	if !errors.Is(err, dockerservices.ErrAdopt) || j.Owner != "" {
		t.Errorf("Up = %+v, %v", j, err)
	}
	if _, err := p.Down(t.Context(), r); !errors.Is(err, dockerservices.ErrForeign) {
		t.Errorf("a run's Down cleaned another invocation's journal: %v", err)
	}
	got, err := journal.Read(r.Directory)
	if err != nil || got.Owner != other.Owner {
		t.Errorf("the journal changed: %+v, %v", got, err)
	}
	if len(h.verbs()) != 0 {
		t.Errorf("commands ran: %v", h.verbs())
	}
}

func TestUnitAFailedUpReturnsItsJournalForCleanup(t *testing.T) {
	for name, change := range map[string]func(*host){
		"apply fails":     func(h *host) { h.fail = "terraform apply" },
		"Gitea bootstrap": func(h *host) { h.fail = "docker exec" },
		"another owner's out": func(h *host) {
			h.output = map[string]any{"schema": 1, "owner": journal.NewOwner(), "batch": "policies"}
		},
		"an unknown key": func(h *host) { h.output = map[string]any{"schema": 1, "extra": true} },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHost(t)
			h.services = &services{answers: []string{"200"}}
			change(h)
			p := h.platform(root(t))
			p.ReadyBound = 50 * time.Millisecond
			r, _ := newRun(t)
			j, err := p.Up(t.Context(), r)
			if err == nil || j.Owner != r.Owner {
				t.Errorf("Up = %+v, %v; want the journal and an error", j, err)
			}
			if _, err := os.Stat(filepath.Join(r.Directory, dockerservices.ReadinessFile)); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("readiness.json written after a failure: %v", err)
			}
		})
	}
}

func TestUnitReadinessSurvivesStartupDisconnects(t *testing.T) {
	h := newHost(t)
	h.services = &services{answers: []string{"disconnect", "503", "200"}}
	up(t, h, h.platform(root(t)))
	if got := h.services.counts(); got["/health/ready"] != 3 || got["/api/healthz"] != 3 {
		t.Errorf("probes %v", got)
	}
}

func TestUnitReadinessFailsAtItsBoundBeforePostgreSQLIsAsked(t *testing.T) {
	h := newHost(t)
	h.services = &services{answers: []string{"disconnect"}}
	p := h.platform(root(t))
	p.ReadyBound = 50 * time.Millisecond
	r, _ := newRun(t)
	_, err := p.Up(t.Context(), r)
	if !errors.Is(err, dockerservices.ErrNotReady) || !strings.Contains(err.Error(), "/health/ready") {
		t.Errorf("Up = %v", err)
	}
	if h.ran("docker exec") || h.services.counts()["/api/healthz"] != 0 {
		t.Errorf("readiness went on after the object store: %v %v", h.verbs(), h.services.counts())
	}
}

func TestUnitReadinessWaitsForPostgreSQL(t *testing.T) {
	h := newHost(t)
	h.services = &services{answers: []string{"200"}}
	h.fail = "docker exec"
	p := h.platform(root(t))
	p.ReadyBound = 50 * time.Millisecond
	r, _ := newRun(t)
	if _, err := p.Up(t.Context(), r); !errors.Is(err, dockerservices.ErrNotReady) || !strings.Contains(err.Error(), "PostgreSQL") {
		t.Errorf("Up = %v", err)
	}
}

func TestUnitReadinessWaitsForDexDiscoveryWithTheConfiguredIssuer(t *testing.T) {
	for name, prefix := range map[string]string{"root issuer": "", "issuer with path": "/idp"} {
		t.Run(name, func(t *testing.T) {
			issuer := "https://dex.infraweave.test:5556" + prefix
			discovery := prefix + "/.well-known/openid-configuration"
			h := newHost(t)
			h.dexIssuer = issuer
			h.services = &services{answers: []string{"disconnect", "503", "200"}, discoveredIssuer: issuer}
			up(t, h, h.platform(root(t)))
			if got := h.services.counts()[discovery]; got != 3 {
				t.Errorf("Dex discovery probes = %d, want three", got)
			}
		})
	}
}

func TestUnitReadinessRejectsADifferentDexIssuer(t *testing.T) {
	h := newHost(t)
	h.dexIssuer = "https://dex.infraweave.test:5556"
	h.services = &services{answers: []string{"200"}, discoveredIssuer: "https://wrong.infraweave.test:5556"}
	p := h.platform(root(t))
	p.ReadyBound = time.Second
	r, _ := newRun(t)
	_, err := p.Up(t.Context(), r)
	if !errors.Is(err, dockerservices.ErrNotReady) || !strings.Contains(err.Error(), "Dex discovery") {
		t.Fatalf("Up = %v, want Dex readiness error", err)
	}
	if h.services.counts()["/.well-known/openid-configuration"] == 0 {
		t.Error("the probe did not read the discovery document")
	}
}

func TestUnitReadinessStopsWhenTheRunIsInterrupted(t *testing.T) {
	h := newHost(t)
	h.services = &services{answers: []string{"503"}}
	p := h.platform(root(t))
	p.Poll = time.Hour
	r, _ := newRun(t)
	ctx, cancel := contextCancelledOnProbe(t, h)
	defer cancel()
	if _, err := p.Up(ctx, r); !errors.Is(err, dockerservices.ErrNotReady) || !errors.Is(err, errInterrupted) {
		t.Errorf("Up = %v", err)
	}
}

func TestUnitDownDestroysVerifiesAbsenceAndIsSafeTwice(t *testing.T) {
	h := newHost(t)
	p := h.platform(root(t))
	r := up(t, h, p)
	for i := range 2 {
		c, err := p.Down(t.Context(), r)
		if err != nil || !c.Passed || !c.PrivateInputsRemoved || c.EmptyState == nil || !*c.EmptyState || !c.After.Absent() {
			t.Fatalf("Down %d = %+v, %v", i+1, c, err)
		}
		if i == 0 && (c.Before == nil || len(c.Before.Containers) != 3) {
			t.Errorf("the first Down found nothing before: %+v", c.Before)
		}
		var record map[string]any
		readJSON(t, filepath.Join(r.Directory, journal.CleanupFile), &record)
		for _, key := range []string{"owner", "before", "after", "emptyState", "passed", "privateInputsRemoved"} {
			if _, ok := record[key]; !ok {
				t.Errorf("cleanup.json has no %s: %v", key, record)
			}
		}
	}
	if n := strings.Count(strings.Join(h.verbs(), ","), "terraform destroy"); n != 1 {
		t.Errorf("destroyed %d times: %v", n, h.verbs())
	}
	for _, file := range []string{"pki/gitea-key.pem", terraform.PlanFile} {
		if _, err := os.Stat(filepath.Join(r.Directory, file)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s survived a verified cleanup: %v", file, err)
		}
	}
	if _, err := os.Stat(filepath.Join(r.Directory, journal.File)); err != nil {
		t.Errorf("the journal is gone: %v", err)
	}
}

func TestUnitDownReportsResourcesStillCarryingTheOwnerLabel(t *testing.T) {
	h := newHost(t)
	p := h.platform(root(t))
	r := up(t, h, p)
	h.remain = true
	c, err := p.Down(t.Context(), r)
	if !errors.Is(err, dockerservices.ErrAbsence) || !strings.Contains(err.Error(), "containers [aaaaaaaaaaaa]") || c.Passed {
		t.Errorf("Down = %+v, %v", c, err)
	}
	var record journal.Cleanup
	readJSON(t, filepath.Join(r.Directory, journal.CleanupFile), &record)
	if record.Passed || record.PrivateInputsRemoved || len(record.After.Containers) != 1 {
		t.Errorf("cleanup.json = %+v", record)
	}
	if _, err := os.Stat(filepath.Join(r.Directory, "pki", pki.Key)); err != nil {
		t.Errorf("a private input went before absence was verified: %v", err)
	}
}

func TestUnitCleanupRefusesAnotherInvocationsTerraformState(t *testing.T) {
	h := newHost(t)
	p := h.platform(root(t))
	r := up(t, h, p)
	h.owner = journal.NewOwner()
	if _, err := p.Down(t.Context(), r); !errors.Is(err, terraform.ErrOwner) {
		t.Errorf("Down = %v", err)
	}
	if h.ran("terraform destroy") {
		t.Errorf("destroyed another owner's state: %v", h.verbs())
	}
	if _, err := os.Stat(filepath.Join(r.Directory, journal.File)); err != nil {
		t.Errorf("the journal is gone: %v", err)
	}
}

func TestUnitDownOfANeverAppliedRunVerifiesAbsence(t *testing.T) {
	h := newHost(t)
	h.fail = "terraform init"
	p := h.platform(root(t))
	r, _ := newRun(t)
	if _, err := p.Up(t.Context(), r); err == nil {
		t.Fatal("Up passed with a failing init")
	}
	c, err := p.Down(t.Context(), r)
	if err != nil || !c.Passed || !*c.EmptyState {
		t.Errorf("Down = %+v, %v", c, err)
	}
	if h.ran("terraform state") {
		t.Errorf("read a state that was never written: %v", h.verbs())
	}
}

func TestUnitDownWithoutAJournalFails(t *testing.T) {
	h := newHost(t)
	if _, err := h.platform(root(t)).Down(t.Context(), platform.Run{Directory: t.TempDir()}); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Down = %v", err)
	}
}

func TestUnitOwnedRefusesAMalformedOwnerBeforeDockerIsAsked(t *testing.T) {
	h := newHost(t)
	if _, err := h.platform(root(t)).Owned(t.Context(), "unrelated-container"); !errors.Is(err, journal.ErrOwner) {
		t.Errorf("Owned = %v", err)
	}
	if len(h.verbs()) != 0 {
		t.Errorf("Docker was asked: %v", h.verbs())
	}
}

func TestUnitAFailingDockerFailsTheCleanup(t *testing.T) {
	h := newHost(t)
	p := h.platform(root(t))
	r := up(t, h, p)
	h.dockerDown = true
	if _, err := p.Down(t.Context(), r); err == nil {
		t.Error("Down passed without Docker")
	}
}

func TestUnitPinsAreImmutableDigests(t *testing.T) {
	digest := regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)
	for name, image := range dockerservices.Pins() {
		if !digest.MatchString(image) {
			t.Errorf("%s = %s", name, image)
		}
	}
}

func TestUnitTheDockerHostIsTheEnvironmentsOrTheContexts(t *testing.T) {
	h := newHost(t)
	p := h.platform(root(t))
	p.Environ = func() []string { return []string{"DOCKER_HOST=tcp://127.0.0.1:2375"} }
	r := up(t, h, p)
	if h.ran("docker context") {
		t.Errorf("asked the context although DOCKER_HOST is set: %v", h.verbs())
	}
	h.fail = "docker context"
	p.Environ = func() []string { return nil }
	if _, err := p.Down(t.Context(), r); err == nil || !strings.Contains(err.Error(), "the Docker host") {
		t.Errorf("Down = %v", err)
	}
}

func TestUnitNewResolvesTheRootAgainstTheRepository(t *testing.T) {
	p := dockerservices.New(dockerservices.Settings{}, "/repo")
	if p.Root != filepath.Join("/repo", filepath.FromSlash(dockerservices.DefaultRoot)) || p.Terraform != "terraform" || p.Docker != "docker" {
		t.Errorf("New = %+v", p)
	}
	abs := filepath.Join(t.TempDir(), "services")
	if p := dockerservices.New(dockerservices.Settings{Root: abs}, "/repo"); p.Root != abs {
		t.Errorf("an absolute root moved: %s", p.Root)
	}
}

func TestUnitDiagnosticsNeverPublishTheGiteaKey(t *testing.T) {
	r, _ := newRun(t)
	if err := os.Mkdir(filepath.Join(r.Directory, "pki"), 0o700); err != nil {
		t.Fatal(err)
	}
	key := "-----BEGIN PRIVATE KEY-----\nlocal-test-key\n-----END PRIVATE KEY-----\n"
	if err := os.WriteFile(filepath.Join(r.Directory, "pki", pki.Key), []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	quoted, _ := json.Marshal(key)
	other := "-----BEGIN EC PRIVATE KEY-----\nanother\n-----END EC PRIVATE KEY-----"
	forms := []string{key, string(quoted[1 : len(quoted)-1]), base64.StdEncoding.EncodeToString([]byte(key)), other}
	log := strings.Join(forms, "\n") + "\nresource creation failed\n"
	if err := os.WriteFile(filepath.Join(r.Directory, terraform.LogFile), []byte(log), 0o600); err != nil {
		t.Fatal(err)
	}
	p := newHost(t).platform(root(t))
	if err := p.Diagnostics(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, filepath.Join(r.Directory, evidence.Directory, terraform.LogFile))
	if err != nil {
		t.Fatal(err)
	}
	published := string(raw)
	for _, form := range forms {
		if strings.Contains(published, form) {
			t.Errorf("published %q", form)
		}
	}
	if !strings.Contains(published, "resource creation failed") || !strings.Contains(published, dockerservices.PrivateKeyMarker) {
		t.Errorf("published %q", published)
	}
}

func TestUnitDiagnosticsOfARunWithoutTerraformKeepNothing(t *testing.T) {
	r, _ := newRun(t)
	if err := newHost(t).platform(root(t)).Diagnostics(t.Context(), r); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(r.Directory)
	if len(entries) != 0 {
		t.Errorf("kept %v", entries)
	}
}

var errInterrupted = errors.New("interrupted")

// contextCancelledOnProbe is a context cancelled, with errInterrupted as
// its cause, once a service is first probed.
func contextCancelledOnProbe(t *testing.T, h *host) (context.Context, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancelCause(t.Context())
	h.services.onProbe = func() { cancel(errInterrupted) }
	return ctx, func() { cancel(nil) }
}

func TestUnitADockerThatPrintsNoServerFailsPreflight(t *testing.T) {
	h := newHost(t)
	h.silent = true
	r, _ := newRun(t)
	if _, err := h.platform(root(t)).Preflight(t.Context(), r); !errors.Is(err, dockerservices.ErrPrerequisite) ||
		!strings.Contains(err.Error(), "printed no server version") {
		t.Errorf("Preflight = %v", err)
	}
}

func TestUnitUpFailsWithoutItsDirectoryOrWithAFixtureInPlace(t *testing.T) {
	h := newHost(t)
	p := h.platform(root(t))
	r, _ := newRun(t)
	r.Directory = filepath.Join(r.Directory, "missing")
	if j, err := p.Up(t.Context(), r); err == nil || j.Owner != "" {
		t.Errorf("Up without its directory = %+v, %v", j, err)
	}
	r, _ = newRun(t)
	if err := os.Mkdir(filepath.Join(r.Directory, dockerservices.PKIDirectory), 0o700); err != nil {
		t.Fatal(err)
	}
	if j, err := p.Up(t.Context(), r); !errors.Is(err, pki.ErrTLS) || j.Owner != r.Owner {
		t.Errorf("Up over an existing fixture = %+v, %v", j, err)
	}
	if h.ran("terraform init") {
		t.Errorf("applied without a fixture: %v", h.verbs())
	}
}

func TestUnitAGiteaCAThatIsNoCertificateFailsReadiness(t *testing.T) {
	for name, file := range map[string]string{"missing": "missing.pem", "not a certificate": pki.Key} {
		t.Run(name, func(t *testing.T) {
			h := newHost(t)
			h.services = &services{answers: []string{"200"}}
			h.caFile = file
			r, _ := newRun(t)
			if _, err := h.platform(root(t)).Up(t.Context(), r); err == nil || !strings.Contains(err.Error(), "gitea CA") && !errors.Is(err, dockerservices.ErrOutput) {
				t.Errorf("Up = %v", err)
			}
		})
	}
}

func TestUnitDiagnosticsFailWhenTheLogCannotBeRead(t *testing.T) {
	r, _ := newRun(t)
	if err := os.Mkdir(filepath.Join(r.Directory, terraform.LogFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := newHost(t).platform(root(t)).Diagnostics(t.Context(), r); err == nil {
		t.Error("Diagnostics read a directory as the log")
	}
}

func TestUnitTheProcessEnvironmentNamesTheDockerHost(t *testing.T) {
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:2375")
	h := newHost(t)
	p := h.platform(root(t))
	p.Environ = nil
	up(t, h, p)
	if h.ran("docker context") {
		t.Errorf("asked the context although DOCKER_HOST is set: %v", h.verbs())
	}
}
