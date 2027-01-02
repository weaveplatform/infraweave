package hostedvcsproviders_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/hostedvcsproviderstest"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/internal/platform/private"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// run is a vcs run of the tests: the platform, its fakes and the options
// RunSuite takes.
type run struct {
	p       *hostedvcsproviders.Provisioner
	cmds    *hostedvcsproviderstest.Commands
	tunnels *hostedvcsproviderstest.Tunnels
	events  *hostedvcsproviderstest.Events
	lab     acceptancerun.Lab
	o       acceptancerun.Options
	env     map[string]string
	out     *strings.Builder
	// phase is what each feature phase returns.
	phase func(name string) (journal.Result, error)
	// unreachable is what proving the quick tunnel reachable returns.
	unreachable error
}

func newRun(t *testing.T, pv hostedvcsproviders.Provider, store *hostedvcsproviderstest.Store) *run {
	t.Helper()
	repo := t.TempDir()
	for _, dir := range []string{filepath.Join(hostedvcsproviders.Roots, pv.Spec().Name), localdockerservices.DefaultRoot} {
		d := filepath.Join(repo, filepath.FromSlash(dir))
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "main.tf"), []byte("terraform {\n  backend \"local\" {}\n}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := &run{
		events: &hostedvcsproviderstest.Events{},
		env:    map[string]string{"LAB_HOSTED_ORGANIZATION": "hosted-org", "LAB_HOSTED_TOKEN": "hosted-token"},
		out:    &strings.Builder{},
	}
	r.cmds = hostedvcsproviderstest.NewCommands(t, api{store}, r.events, true)
	r.tunnels = &hostedvcsproviderstest.Tunnels{Events: r.events, Public: "https://run.trycloudflare.com"}
	r.p = hostedvcsproviders.New(hostedvcsproviders.Settings{Provider: pv.Spec().Name}, repo, hostedvcsproviders.MustRegistry(pv))
	r.p.Commands, r.p.Tunnels = r.cmds, r.tunnels
	r.p.Reach = func(_ context.Context, public, listen string) error {
		r.events.Add("reach " + public + " " + listen)
		return r.unreachable
	}
	r.p.Environ = func() []string {
		out := make([]string, 0, len(r.env))
		for k, v := range r.env {
			out = append(out, k+"="+v)
		}
		return out
	}
	r.p.Wait = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	r.phase = func(string) (journal.Result, error) {
		return journal.Result{Passed: true, Census: &journal.Census{GherkinFeatureScenarios: 2, Steps: 5}}, nil
	}
	r.p.RunPhase = func(_ context.Context, _ acceptancerun.Lab, _ testinfrastructure.Provisioner, o acceptancerun.Options) (journal.Result, error) {
		r.events.Add("phase " + filepath.Base(o.Directory))
		return r.phase(filepath.Base(o.Directory))
	}
	r.lab = acceptancerun.Lab{Commands: r.cmds, Go: "go", Git: "git", Out: r.out, Progress: evidence.NewProgress(r.out, &evidence.Redactor{})}
	r.o = acceptancerun.Options{
		Suite: capabilityprofile.Definition{
			HostingEnvironment:            capabilityprofile.HostingEnvironmentLocalMachine,
			Name:                          "vcs",
			Target:                        capabilityprofile.TargetProcess,
			ProvisionedTestInfrastructure: capabilityprofile.InfrastructureHostedVCSProviders,
			GherkinPlacement:              "vcs-provider-integration",
			GherkinFeaturePath:            "features",
		},
		Platform:  capabilityprofile.InfrastructureHostedVCSProviders,
		Root:      repo,
		Directory: t.TempDir(),
	}
	return r
}

func (r *run) suite(t *testing.T) (journal.Result, error) {
	t.Helper()
	return r.p.RunSuite(t.Context(), r.lab, r.o)
}

func (r *run) cleanup(t *testing.T) (journal.Cleanup, hostedvcsproviders.Cleanup) {
	t.Helper()
	var c journal.Cleanup
	if err := journal.ReadJSON(filepath.Join(r.o.Directory, journal.CleanupFile), &c); err != nil {
		t.Fatal(err)
	}
	var v hostedvcsproviders.Cleanup
	if len(c.VCS) > 0 {
		if err := json.Unmarshal(c.VCS, &v); err != nil {
			t.Fatal(err)
		}
	}
	return c, v
}

func TestUnitAVCSRunRefusesTheFeatureOptionsItDoesNotTake(t *testing.T) {
	r := newRun(t, newProvider(), &hostedvcsproviderstest.Store{})
	r.o.Features = []string{"features/vcs/sources.feature"}
	if _, err := r.suite(t); !errors.Is(err, hostedvcsproviders.ErrPlatform) || !strings.Contains(err.Error(), "sources, webhooks, feedback") {
		t.Errorf("--features = %v", err)
	}
	r.cmds.Fail["git -C"] = 128
	if _, err := r.suite(t); !errors.Is(err, hostedvcsproviders.ErrPlatform) {
		t.Errorf("a repository without a revision = %v", err)
	}
}

func TestUnitAVCSRunThatFailsItsPreflightStartsNothing(t *testing.T) {
	for name, change := range map[string]func(*run, *provider){
		"provider": func(r *run, _ *provider) { r.p.Provider = "" },
		"unknown":  func(r *run, _ *provider) { r.p.Provider = "gitea" },
		"root":     func(r *run, _ *provider) { _ = os.RemoveAll(filepath.Join(r.o.Root, hostedvcsproviders.Roots)) },
		"check":    func(_ *run, p *provider) { p.errs["check"] = errStep },
		"docker":   func(r *run, _ *provider) { r.cmds.Fail["docker version"] = 1 },
		"secret":   func(r *run, _ *provider) { delete(r.env, "LAB_HOSTED_TOKEN") },
	} {
		pv := newProvider()
		r := newRun(t, pv, pv.store)
		change(r, pv)
		result, err := r.suite(t)
		if err == nil || result.Passed || result.Error == "" || result.Skipped != "" {
			t.Errorf("%s: %+v, %v", name, result, err)
		}
		if _, err := os.Stat(filepath.Join(r.o.Directory, journal.File)); !errors.Is(err, os.ErrNotExist) || len(r.events.All()) != 0 {
			t.Errorf("%s: the run started %v", name, r.events.All())
		}
	}
}

func TestUnitAVCSRunCleansUpWhateverItStarted(t *testing.T) {
	for _, step := range []string{"start", "environment", "sweep", "testenv"} {
		pv := newProvider()
		r := newRun(t, pv, pv.store)
		pv.errs[step] = errStep
		result, err := r.suite(t)
		if !errors.Is(err, errStep) || result.Passed {
			t.Errorf("%s: %+v, %v", step, result, err)
			continue
		}
		// Without its environment, the provider's cleanup fails too.
		c, v := r.cleanup(t)
		if c.Passed == (step == "environment") || (result.Cleanup == nil) != (step == "environment") {
			t.Errorf("%s: cleanup %+v", step, c)
		}
		if !v.Stopped || r.tunnels.Opened() != 0 {
			t.Errorf("%s: the provider %+v, %d tunnels", step, v, r.tunnels.Opened())
		}
	}
}

func TestUnitAVCSRunNamesTheTerraformStepThatFailed(t *testing.T) {
	for _, verb := range []string{"init", "plan", "output"} {
		pv := newProvider()
		r := newRun(t, pv, pv.store)
		r.cmds.Fail["terraform "+verb] = 1
		if result, err := r.suite(t); err == nil || result.Passed || !strings.Contains(err.Error(), "hosted") {
			t.Errorf("terraform %s failing = %v", verb, err)
		}
	}
}

func TestUnitAVCSRunNamesATunnelThatDidNotOpen(t *testing.T) {
	pv := newProvider()
	r := newRun(t, pv, pv.store)
	r.tunnels.Fail = errStep
	if _, err := r.suite(t); !errors.Is(err, errStep) || !strings.Contains(err.Error(), "quick tunnel, which did not open") ||
		strings.Contains(err.Error(), "cloudflared's log") {
		t.Errorf("a tunnel that did not open = %v", err)
	}
}

// cloudflared's reason for ending stays out of the error and in the run's
// evidence, redacted, where the error points.
func TestUnitAVCSRunKeepsTheLogOfATunnelThatDidNotOpen(t *testing.T) {
	pv := newProvider()
	r := newRun(t, pv, pv.store)
	r.tunnels.Fail = errStep
	r.tunnels.Log = "failed to request quick Tunnel: 429 Too Many Requests hosted-token\n"
	_, err := r.suite(t)
	if !errors.Is(err, errStep) || strings.Contains(err.Error(), "429") ||
		!strings.Contains(err.Error(), "cloudflared's log of the last session is evidence/"+hostedvcsproviders.TunnelLog) {
		t.Errorf("a tunnel that did not open = %v", err)
	}
	raw, err := os.ReadFile(filepath.Join(r.o.Directory, evidence.Directory, hostedvcsproviders.TunnelLog)) //nolint:forbidigo // the evidence the run just wrote
	if err != nil || !strings.Contains(string(raw), "429 Too Many Requests") || strings.Contains(string(raw), "hosted-token") {
		t.Errorf("the kept log = %q, %v", raw, err)
	}
}

// The quick tunnel is proved to reach the listener's address after it
// opens and before the root is applied or any phase runs, so no hook
// points at a URL a provider cannot resolve yet.
func TestUnitAVCSRunProvesItsQuickTunnelReachableBeforeAnyHook(t *testing.T) {
	pv := newProvider()
	r := newRun(t, pv, pv.store)
	result, err := r.suite(t)
	if err != nil || !result.Passed {
		t.Fatalf("the run = %+v, %v", result, err)
	}
	events := r.events.All()
	reach := slices.Index(events, "reach https://run.trycloudflare.com 127.0.0.1:"+hostedvcsproviders.Listener)
	opened := slices.Index(events, "tunnel open")
	first := slices.IndexFunc(events, func(e string) bool {
		return strings.HasPrefix(e, "terraform apply") || strings.HasPrefix(e, "phase ")
	})
	if reach < 0 || opened < 0 || first < 0 || reach < opened || reach > first {
		t.Errorf("events %v; want the reach proof after the tunnel opens and before any apply or phase", events)
	}
	for _, line := range []string{"waiting up to 10m00s for the quick tunnel to resolve publicly and reach the run", "the quick tunnel reaches the run after"} {
		if !strings.Contains(r.out.String(), line) {
			t.Errorf("the progress omits %q: %s", line, r.out.String())
		}
	}
}

// A tunnel that is never proved reachable fails the run before any hook,
// naming why, and is stopped by the run's cleanup.
func TestUnitAVCSRunWhoseQuickTunnelIsNotReachableFailsBeforeAnyHook(t *testing.T) {
	pv := newProvider()
	r := newRun(t, pv, pv.store)
	r.unreachable = fmt.Errorf("%w within 10m0s: run.trycloudflare.com: it never resolved through Google 8.8.8.8", tunnel.ErrUnreachable)
	result, err := r.suite(t)
	if !errors.Is(err, tunnel.ErrUnreachable) || result.Passed ||
		!strings.Contains(err.Error(), "quick tunnel, which opened but did not reach the run") {
		t.Fatalf("an unreachable tunnel = %+v, %v", result, err)
	}
	if slices.ContainsFunc(r.events.All(), func(e string) bool {
		return strings.HasPrefix(e, "terraform apply") || strings.HasPrefix(e, "phase ")
	}) {
		t.Errorf("an unreachable tunnel applied or ran a phase: %v", r.events.All())
	}
	if r.tunnels.Opened() != 0 || !slices.Contains(r.events.All(), "tunnel stop") {
		t.Errorf("the unreachable tunnel was not stopped: %v", r.events.All())
	}
}

// The bare hostname of an unreachable tunnel, which its error names, is
// as secret as the tunnel's URL: result.json and the progress carry it
// redacted, and in GitHub Actions it is masked in the job's log.
func TestUnitAnUnreachableTunnelsHostnameIsRedactedAndMasked(t *testing.T) {
	pv := newProvider()
	r := newRun(t, pv, pv.store)
	r.env["GITHUB_ACTIONS"] = "true"
	r.unreachable = fmt.Errorf("%w within 10m0s: run.trycloudflare.com: it never resolved through Google 8.8.8.8", tunnel.ErrUnreachable)
	result, err := r.suite(t)
	if !errors.Is(err, tunnel.ErrUnreachable) || !strings.Contains(err.Error(), "run.trycloudflare.com") {
		t.Fatalf("an unreachable tunnel = %v; want its error to name the hostname", err)
	}
	if strings.Contains(result.Error, "run.trycloudflare.com") || !strings.Contains(result.Error, "it never resolved through Google 8.8.8.8") {
		t.Errorf("result.Error = %q; want the hostname redacted and the check kept", result.Error)
	}
	raw, err := os.ReadFile(filepath.Join(r.o.Directory, journal.ResultFile)) //nolint:forbidigo // the result the run just wrote
	if err != nil || strings.Contains(string(raw), "run.trycloudflare.com") {
		t.Errorf("result.json = %s, %v; want the hostname redacted", raw, err)
	}
	if !strings.Contains(r.out.String(), "::add-mask::run.trycloudflare.com\n") {
		t.Errorf("the job's log does not mask the hostname: %s", r.out.String())
	}
	for line := range strings.SplitSeq(r.out.String(), "\n") {
		if strings.Contains(line, "run.trycloudflare.com") && !strings.HasPrefix(line, "::add-mask::") {
			t.Errorf("the progress names the hostname: %q", line)
		}
	}
}

// A bridged provider opens no tunnel, so it has none to prove.
func TestUnitABridgedProviderProvesNoTunnel(t *testing.T) {
	pv := newBridged()
	r := newRun(t, pv, pv.store)
	if _, err := r.suite(t); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(r.events.All(), func(e string) bool { return strings.HasPrefix(e, "reach ") }) {
		t.Errorf("a bridged provider proved a tunnel: %v", r.events.All())
	}
}

func TestUnitAVCSRunRetriesATransientApplyAndNoOther(t *testing.T) {
	pv := newProvider()
	r := newRun(t, pv, pv.store)
	r.cmds.FailApply = []string{"Error: 503 Service Unavailable", "Error: HTTP 502", "Error: i/o timeout"}
	result, err := r.suite(t)
	if err == nil || !strings.Contains(err.Error(), "after 3 attempts") || result.Passed {
		t.Errorf("three transient failures = %v", err)
	}
	pv = newProvider()
	r = newRun(t, pv, pv.store)
	r.cmds.FailApply = []string{"Error: Invalid credentials"}
	if _, err := r.suite(t); err == nil || strings.Contains(err.Error(), "attempts") {
		t.Errorf("a failure that is not transient = %v", err)
	}
	if n := strings.Count(strings.Join(r.events.All(), "\n"), "terraform apply"); n != 1 {
		t.Errorf("%d applies of a failure that is not transient", n)
	}
	if _, ok := terraform.Retryable(errStep); ok {
		t.Error("an error that is no Terraform failure is transient")
	}
}

func TestUnitAVCSRunRunsEveryPhaseAndReportsThoseThatFailed(t *testing.T) {
	pv := newProvider()
	r := newRun(t, pv, pv.store)
	r.cmds.Fail["go test"] = 1
	r.phase = func(name string) (journal.Result, error) {
		switch name {
		case "sources":
			return journal.Result{Passed: false, Census: &journal.Census{GherkinFeatureScenarios: 1}}, nil
		case "webhooks":
			return journal.Result{}, errors.New("webhooks: token hosted-token refused")
		}
		return journal.Result{Passed: true}, nil
	}
	result, err := r.suite(t)
	if !errors.Is(err, acceptancerun.ErrFailed) || !strings.Contains(err.Error(), "source, sources, webhooks") {
		t.Fatalf("failed phases = %v", err)
	}
	if len(result.Phases) != 4 || !result.Phases[3].Passed || result.Phases[2].Error == "" || strings.Contains(result.Phases[2].Error, "hosted-token") {
		t.Errorf("phases %+v", result.Phases)
	}
	if !strings.Contains(result.Phases[0].Error, "TestE2EHostedSourceContract") {
		t.Errorf("the source contract's failure %q", result.Phases[0].Error)
	}
}

func TestUnitAVCSRunCountsItsPhasesScenarios(t *testing.T) {
	pv := newProvider()
	r := newRun(t, pv, pv.store)
	r.env["GITHUB_ACTIONS"], r.env["GITHUB_RUN_ID"] = "true", "777"
	stale := hostedvcsproviders.RepositoryPrefix + "1-left"
	pv.store.Create(stale)
	result, err := r.suite(t)
	if err != nil || !result.Passed || result.Census == nil || result.GherkinFeatureScenarios != 6 || result.Steps != 15 {
		t.Fatalf("the run = %+v, %v", result, err)
	}
	if pv.store.Has(stale) || !strings.Contains(r.out.String(), "swept 1 repositories more than a day old: "+stale) {
		t.Error("the run kept a repository a day old")
	}
	if !strings.Contains(r.out.String(), "::add-mask::hosted-token") {
		t.Error("the token is not masked in Actions")
	}
	if strings.Contains(r.out.String(), "::add-mask::hosted-org") {
		t.Error("the organization's name, a variable, is masked as a credential")
	}
	var rec map[string]any
	if err := journal.ReadJSON(filepath.Join(r.o.Directory, hostedvcsproviders.RecordFile), &rec); err != nil || !strings.HasSuffix(rec["suffix"].(string), "-777") {
		t.Errorf("the record %v, %v", rec, err)
	}
	_, v := r.cleanup(t)
	if v.Hooks != "detached" || v.Tunnel != "stopped" || !v.Stopped || v.Terraform == nil || v.Remaining == nil {
		t.Errorf("the cleanup %+v", v)
	}
	raw, err := repofiles.Read(t, filepath.Join(r.o.Directory, hostedvcsproviders.SourcePhase, evidence.Directory, hostedvcsproviders.SourceLog))
	if err != nil || !strings.Contains(string(raw), "--- PASS") {
		t.Errorf("the source log %q, %v", raw, err)
	}
}

func TestUnitAVCSRunAdoptsNoDirectory(t *testing.T) {
	pv := newProvider()
	r := newRun(t, pv, pv.store)
	if err := journal.WriteJSON(filepath.Join(r.o.Directory, journal.File), map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.suite(t); !errors.Is(err, localdockerservices.ErrAdopt) {
		t.Errorf("a directory with a journal = %v", err)
	}
}

func TestUnitABridgedProviderDeliversOverTheDockerBridge(t *testing.T) {
	pv := newBridged()
	r := newRun(t, pv, pv.store)
	result, err := r.suite(t)
	if err != nil || !result.Passed {
		t.Fatalf("the run = %+v, %v", result, err)
	}
	if slices.ContainsFunc(r.events.All(), func(e string) bool { return strings.HasPrefix(e, "tunnel") }) {
		t.Errorf("a bridged provider opened a tunnel: %v", r.events.All())
	}
	pv = newBridged()
	r = newRun(t, pv, pv.store)
	r.cmds.Gateway = ""
	if _, err := r.suite(t); !errors.Is(err, hostedvcsproviders.ErrContainer) {
		t.Errorf("no gateway = %v", err)
	}
}

func TestUnitABridgedProvidersReadbackAfterItsContainerIsGoneIsTheContainersAbsence(t *testing.T) {
	pv := newBridged()
	r := newRun(t, pv, pv.store)
	if result, err := r.suite(t); err != nil || !result.Passed {
		t.Fatalf("the run = %+v, %v", result, err)
	}
	down := testinfrastructure.Run{Suite: r.o.Suite, Platform: r.o.Platform, Directory: r.o.Directory}
	c, err := r.p.Down(t.Context(), down)
	_, v := r.cleanup(t)
	if err != nil || !c.Passed || v.Remaining == nil || !v.Remaining.ContainerGone || !v.Remaining.Absent() {
		t.Fatalf("a down after the container went = %+v, %+v, %v", c, v, err)
	}
	r.cmds.Fail["docker ps"] = 1
	if _, err := r.p.Down(t.Context(), down); !errors.Is(err, hostedvcsproviders.ErrRemains) || !strings.Contains(err.Error(), "docker ps") {
		t.Errorf("a down that cannot list the container = %v", err)
	}
	if _, v := r.cleanup(t); v.Remaining != nil {
		t.Errorf("a readback that could not list the container = %+v", *v.Remaining)
	}
}

func TestUnitAnAppProviderRestoresItsHook(t *testing.T) {
	pv := &app{provider: newProvider()}
	pv.spec.Name, pv.spec.Test = "apped", "TestE2EAppedSourceContract"
	r := newRun(t, pv, pv.store)
	if result, err := r.suite(t); err != nil || !result.Passed {
		t.Fatalf("the run = %+v, %v", result, err)
	}
	_, v := r.cleanup(t)
	if v.Hooks != "restored" || len(pv.restored) != 1 || pv.restored[0] != filepath.Join(r.o.Directory, hostedvcsproviders.HookDirectory) {
		t.Errorf("the cleanup %+v restored %v", v, pv.restored)
	}
	pv.errs["restore"] = errStep
	r = newRun(t, pv, pv.store)
	if _, err := r.suite(t); !errors.Is(err, hostedvcsproviders.ErrRemains) {
		t.Errorf("a hook that is not restored = %v", err)
	}
}

func TestUnitACleanupReportsWhatRemains(t *testing.T) {
	for name, change := range map[string]func(*run, *provider){
		"destroy":   func(r *run, _ *provider) { r.cmds.Fail["terraform destroy"] = 1 },
		"detach":    func(r *run, _ *provider) { r.cmds.Fail["terraform state"] = 1 },
		"remaining": func(_ *run, p *provider) { p.errs["remaining"] = errStep },
		"left":      func(_ *run, p *provider) { p.left.Hooks = []string{"https://run.trycloudflare.com/hook"} },
		"stop":      func(_ *run, p *provider) { p.errs["stop"] = errStep },
	} {
		pv := newProvider()
		r := newRun(t, pv, pv.store)
		change(r, pv)
		result, err := r.suite(t)
		if !errors.Is(err, hostedvcsproviders.ErrRemains) || result.Passed || result.CleanupError == "" {
			t.Errorf("%s: %+v, %v", name, result, err)
			continue
		}
		c, _ := r.cleanup(t)
		if c.Passed || c.Error == "" {
			t.Errorf("%s: cleanup %+v", name, c)
		}
	}
}

func TestUnitDownResumesFromTheRunsJournals(t *testing.T) {
	pv := newProvider()
	r := newRun(t, pv, pv.store)
	r.phase = func(name string) (journal.Result, error) {
		if name == "sources" {
			// A phase that deployed: its journal is there for Down.
			if err := journal.Write(
				filepath.Join(r.o.Directory, name),
				&journal.Deployment{
					Schema:             journal.Schema,
					Owner:              journal.NewOwner(),
					HostingEnvironment: "local-machine",
					CapabilityProfile:  "local-machine/vcs-provider-integration",
				},
			); err != nil {
				return journal.Result{}, err
			}
		}
		return journal.Result{Passed: true}, nil
	}
	if result, err := r.suite(t); err != nil || !result.Passed {
		t.Fatalf("the run = %+v, %v", result, err)
	}
	c, _ := r.cleanup(t)
	if pc, ok := c.Phases["sources"]; !ok || !pc.Passed || len(c.Phases) != 1 {
		t.Errorf("the phases' cleanup %+v", c.Phases)
	}
	run := testinfrastructure.Run{Suite: r.o.Suite, Platform: capabilityprofile.InfrastructureHostedVCSProviders, Directory: r.o.Directory}
	r.p.Registry = hostedvcsproviders.MustRegistry(newBridged())
	if _, err := r.p.Down(t.Context(), run); !errors.Is(err, hostedvcsproviders.ErrProvider) {
		t.Errorf("a journal of a provider the registry lacks = %v", err)
	}
	if err := os.Remove(filepath.Join(r.o.Directory, journal.File)); err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.Down(t.Context(), run); !errors.Is(err, hostedvcsproviders.ErrPlatform) {
		t.Errorf("no deployment journal = %v", err)
	}
	if err := os.WriteFile(filepath.Join(r.o.Directory, hostedvcsproviders.RecordFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.p.Down(t.Context(), run); err == nil {
		t.Error("an unreadable provider journal passed")
	}
	if _, err := r.p.Down(t.Context(), testinfrastructure.Run{Directory: t.TempDir()}); err == nil {
		t.Error("a directory of neither a run nor a phase passed")
	}
}

func TestUnitTheVCSPlatformOnlyRunsSuites(t *testing.T) {
	pv := newProvider()
	r := newRun(t, pv, pv.store)
	if _, err := r.p.Up(t.Context(), testinfrastructure.Run{}); !errors.Is(err, hostedvcsproviders.ErrPlatform) {
		t.Errorf("Up = %v", err)
	}
	if _, err := r.p.Attach(t.Context(), testinfrastructure.Run{}, journal.Deployment{}); !errors.Is(err, hostedvcsproviders.ErrPlatform) {
		t.Errorf("Attach = %v", err)
	}
	for phase, want := range map[string]string{
		"sources": "features/vcs/sources.feature", "webhooks": "features/vcs/provider_webhooks.feature", "feedback": "features/vcs/provider_feedback.feature",
	} {
		if got := hostedvcsproviders.FeatureFile(phase); got != want {
			t.Errorf("the %s phase runs %s; want %s", phase, got, want)
		}
	}
}

func TestUnitDiagnosticsRedactTheTerraformLog(t *testing.T) {
	pv := newProvider()
	r := newRun(t, pv, pv.store)
	run := testinfrastructure.Run{Directory: r.o.Directory}
	if err := r.p.Diagnostics(t.Context(), run); err != nil {
		t.Errorf("no log = %v", err)
	}
	r.cmds.FailApply = []string{"Error: token hosted-token refused"}
	if _, err := r.suite(t); err == nil {
		t.Fatal("the run passed")
	}
	raw, err := repofiles.Read(t, filepath.Join(r.o.Directory, evidence.Directory, terraform.LogFile))
	if err != nil || strings.Contains(string(raw), "hosted-token") || !strings.Contains(string(raw), "refused") {
		t.Errorf("the published log %q, %v", raw, err)
	}
	bad := t.TempDir()
	if err := os.MkdirAll(filepath.Join(bad, hostedvcsproviders.ProviderDirectory, hostedvcsproviders.StageDirectory, terraform.LogFile), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := r.p.Diagnostics(t.Context(), testinfrastructure.Run{Directory: bad}); err == nil {
		t.Error("a log that is a directory passed")
	}
}

// adopter is a provider whose root imports the run's repositories its
// store holds and the state lacks.
type adopter struct {
	*provider
	managed [][]string
}

func (a *adopter) Adopt(_ context.Context, _ hostedvcsproviders.Host, suffix string, managed []string) ([]string, error) {
	if err := a.errs["adopt"]; err != nil {
		return nil, err
	}
	a.managed = append(a.managed, managed)
	adopt := []string{}
	for i, name := range hostedvcsproviders.Names(suffix) {
		if a.store.Has(name) {
			adopt = append(adopt, []string{"first", "other"}[i])
		}
	}
	return adopt, nil
}

// lostOnCreate is how Terraform reports a resource the provider's read
// dropped straight after its create.
const lostOnCreate = "Error: Provider produced inconsistent result after apply\n\n" +
	"When applying changes to hosted_repository.run[\"other\"], provider produced an\n" +
	"unexpected new value: Root object was present, but now absent.\n\n" +
	"This is a bug in the provider, which should be reported in the provider's own\nissue tracker."

func TestUnitAnAdoptersRetryImportsTheRepositoryItsCreateLost(t *testing.T) {
	pv := &adopter{provider: newProvider()}
	r := newRun(t, pv, pv.store)
	r.cmds.FailApply = []string{lostOnCreate}
	r.cmds.LoseOnFailure = true
	result, err := r.suite(t)
	if err != nil || !result.Passed {
		t.Fatalf("a run whose first apply lost a repository = %+v, %v", result, err)
	}
	var adopted [][]any
	for _, v := range r.cmds.Planned {
		if a, ok := v["adopt"].([]any); ok {
			adopted = append(adopted, a)
		}
	}
	if len(adopted) < 2 || len(adopted[0]) != 0 || len(adopted[1]) != 1 || adopted[1][0] != "other" {
		t.Errorf("the plans adopted %v, want none and then other", adopted)
	}
	if len(pv.managed) < 2 || pv.managed[0] != nil || !slices.Equal(pv.managed[1], []string{"terraform_data.owner"}) {
		t.Errorf("Adopt saw the state %v, want none before the first apply and the failed apply's after it", pv.managed)
	}
	if !strings.Contains(r.out.String(), "holds other, which the state lacks") {
		t.Errorf("the run does not say what it imports:\n%s", r.out.String())
	}
	_, v := r.cleanup(t)
	if v.Remaining == nil || !v.Remaining.Absent() {
		t.Errorf("the cleanup left %+v", v.Remaining)
	}

	pv = &adopter{provider: newProvider()}
	pv.errs["adopt"] = errStep
	r = newRun(t, pv, pv.store)
	if _, err := r.suite(t); !errors.Is(err, errStep) || !strings.Contains(err.Error(), "the repositories hosted holds") {
		t.Errorf("an Adopt that fails = %v", err)
	}
	pv = &adopter{provider: newProvider()}
	r = newRun(t, pv, pv.store)
	r.cmds.FailApply = []string{lostOnCreate}
	r.cmds.LoseOnFailure = true
	r.cmds.Fail["terraform state"] = 1
	if _, err := r.suite(t); err == nil || !strings.Contains(err.Error(), "the repositories of hosted") {
		t.Errorf("a state that cannot be listed = %v", err)
	}
}

func TestUnitAVCSRunKeepsTheTunnelsLogAndMetricsOfAFailedPhaseOnly(t *testing.T) {
	router := chi.NewRouter()
	router.Get("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("go_goroutines 3\ncloudflared_tunnel_total_requests 1\n"))
	})
	srv := httptest.NewServer(router)
	defer srv.Close()
	pv := newProvider()
	r := newRun(t, pv, pv.store)
	r.cmds.Fail["go test"] = 1
	tunnelDir := filepath.Join(r.o.Directory, hostedvcsproviders.ProviderDirectory, hostedvcsproviders.TunnelDirectory)
	r.phase = func(name string) (journal.Result, error) {
		if name != "webhooks" {
			return journal.Result{Passed: true}, nil
		}
		// The fake tunnel opens no session, so the phase leaves what a
		// running cloudflared would.
		session := map[string]string{
			"session.json":    `{"id":"i"}`,
			"cloudflared.log": "INF Unregistered tunnel connection connIndex=0 hosted-token\n",
			"metrics.json":    `{"id":"i","address":"` + strings.TrimPrefix(srv.URL, "http://") + `"}`,
		}
		for file, text := range session {
			if err := os.WriteFile(filepath.Join(tunnelDir, file), []byte(text), 0o600); err != nil {
				return journal.Result{}, err
			}
			// The tunnel reads only files its owner alone can read, Windows included.
			if err := private.Restrict(filepath.Join(tunnelDir, file)); err != nil {
				return journal.Result{}, err
			}
		}
		return journal.Result{Passed: false}, nil
	}
	if _, err := r.suite(t); !errors.Is(err, acceptancerun.ErrFailed) {
		t.Fatalf("err=%v", err)
	}
	read := func(phase, name string) (string, error) {
		raw, err := os.ReadFile(filepath.Join(r.o.Directory, phase, evidence.Directory, name)) //nolint:forbidigo // the evidence the run just wrote
		return string(raw), err
	}
	log, err := read("webhooks", hostedvcsproviders.TunnelLog)
	if err != nil || !strings.Contains(log, "Unregistered tunnel connection") || strings.Contains(log, "hosted-token") {
		t.Fatalf("log=%q err=%v", log, err)
	}
	metrics, err := read("webhooks", hostedvcsproviders.TunnelMetrics)
	if err != nil || !strings.Contains(metrics, "cloudflared_tunnel_total_requests 1") {
		t.Fatalf("metrics=%q err=%v", metrics, err)
	}
	if _, err := read("feedback", hostedvcsproviders.TunnelLog); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a phase that passed keeps the tunnel's log")
	}
}

func TestUnitAVCSRunRecordsAMetricsScrapeThatFailed(t *testing.T) {
	pv := newProvider()
	r := newRun(t, pv, pv.store)
	r.cmds.Fail["go test"] = 1
	tunnelDir := filepath.Join(r.o.Directory, hostedvcsproviders.ProviderDirectory, hostedvcsproviders.TunnelDirectory)
	r.phase = func(name string) (journal.Result, error) {
		if name == "webhooks" {
			if err := os.WriteFile(filepath.Join(tunnelDir, "session.json"), []byte(`{"id":"i"}`), 0o600); err != nil {
				return journal.Result{}, err
			}
			return journal.Result{}, errors.New("no run")
		}
		return journal.Result{Passed: true}, nil
	}
	if _, err := r.suite(t); !errors.Is(err, acceptancerun.ErrFailed) {
		t.Fatalf("err=%v", err)
	}
	raw, err := os.ReadFile(filepath.Join(r.o.Directory, "webhooks", evidence.Directory, hostedvcsproviders.TunnelMetrics)) //nolint:forbidigo // the evidence the run just wrote
	if err != nil || !strings.Contains(string(raw), "no metrics scrape") {
		t.Fatalf("metrics=%q err=%v", raw, err)
	}
}

// Each plan of the root names the executable its seed provisioners run,
// and a run that cannot find it applies nothing.
func TestUnitTheRootsVariablesNameTheLabExecutable(t *testing.T) {
	pv := newProvider()
	r := newRun(t, pv, pv.store)
	r.p.Executable = func() (string, error) { return "/opt/infraweave-lab", nil }
	if result, err := r.suite(t); err != nil || !result.Passed {
		t.Fatalf("the run = %+v, %v", result, err)
	}
	if len(r.cmds.Planned) < 2 {
		t.Fatalf("the run planned %d times, want the apply and the detach", len(r.cmds.Planned))
	}
	for i, v := range r.cmds.Planned {
		if v["lab_executable"] != "/opt/infraweave-lab" {
			t.Errorf("plan %d's lab_executable = %v", i, v["lab_executable"])
		}
	}

	errExecutable := errors.New("no executable")
	pv = newProvider()
	r = newRun(t, pv, pv.store)
	r.p.Executable = func() (string, error) { return "", errExecutable }
	if _, err := r.suite(t); !errors.Is(err, errExecutable) || !strings.Contains(err.Error(), "the infraweave-lab executable") {
		t.Errorf("a run without its executable = %v", err)
	}
	if applied := r.cmds.Ran("terraform"); slices.ContainsFunc(applied, func(s command.Spec) bool { return slices.Contains(s.Args, "apply") }) {
		t.Error("a run without its executable applied its root")
	}

	pv = newProvider()
	r = newRun(t, pv, pv.store)
	calls := 0
	r.p.Executable = func() (string, error) {
		calls++
		if calls > 1 {
			return "", errExecutable
		}
		return "/opt/infraweave-lab", nil
	}
	if _, err := r.suite(t); !errors.Is(err, hostedvcsproviders.ErrRemains) {
		t.Errorf("a detach without its executable = %v", err)
	}
	if c, _ := r.cleanup(t); c.Passed || !strings.Contains(c.Error, "detach the hooks") {
		t.Errorf("the cleanup of a detach without its executable = %+v", c)
	}
}

// A tunnel that opened but never became reachable leaves cloudflared's log
// and metrics in the run's evidence, redacted, and its error names them.
func TestUnitAFailedReachKeepsCloudflaredsLogAndMetrics(t *testing.T) {
	router := chi.NewRouter()
	router.Get("/metrics", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("go_goroutines 3\ncloudflared_tunnel_ha_connections 4\n"))
	})
	srv := httptest.NewServer(router)
	defer srv.Close()
	pv := newProvider()
	r := newRun(t, pv, pv.store)
	tunnelDir := filepath.Join(r.o.Directory, hostedvcsproviders.ProviderDirectory, hostedvcsproviders.TunnelDirectory)
	r.p.Reach = func(context.Context, string, string) error {
		session := map[string]string{
			"cloudflared.log": "INF Registered tunnel connection connIndex=0 https://run.trycloudflare.com hosted-token\n",
			"metrics.json":    `{"id":"i","address":"` + strings.TrimPrefix(srv.URL, "http://") + `"}`,
		}
		for file, text := range session {
			path := filepath.Join(tunnelDir, file)
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				return err
			}
			// The tunnel reads only files its owner alone can read, Windows included.
			if err := private.Restrict(path); err != nil {
				return err
			}
		}
		return fmt.Errorf("%w within 10m0s: it never resolved through Google 8.8.8.8 (last DNS status: NXDOMAIN)", tunnel.ErrUnreachable)
	}
	result, err := r.suite(t)
	if !errors.Is(err, tunnel.ErrUnreachable) || result.Passed {
		t.Fatalf("an unreachable tunnel = %+v, %v", result, err)
	}
	for _, want := range []string{
		"cloudflared's log and metrics are evidence/" + hostedvcsproviders.TunnelLog + " and evidence/" + hostedvcsproviders.TunnelMetrics,
		"(last DNS status: NXDOMAIN)",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error omits %q: %v", want, err)
		}
	}
	read := func(name string) string {
		raw, err := repofiles.Read(t, filepath.Join(r.o.Directory, evidence.Directory, name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return string(raw)
	}
	log := read(hostedvcsproviders.TunnelLog)
	if !strings.Contains(log, "Registered tunnel connection") || strings.Contains(log, "hosted-token") || strings.Contains(log, "run.trycloudflare.com") {
		t.Errorf("the kept log = %q; want it redacted", log)
	}
	if metrics := read(hostedvcsproviders.TunnelMetrics); !strings.Contains(metrics, "cloudflared_tunnel_ha_connections 4") {
		t.Errorf("the kept metrics = %q", metrics)
	}
}

// A tunnel's URL and host name are labelled as a host, apart from the
// credentials, which keep their own label.
func TestUnitTheTunnelHostIsLabelledAsAHost(t *testing.T) {
	pv := newProvider()
	r := newRun(t, pv, pv.store)
	r.env["GITHUB_ACTIONS"] = "true"
	r.unreachable = fmt.Errorf("%w within 10m0s: run.trycloudflare.com hosted-token https://run.trycloudflare.com", tunnel.ErrUnreachable)
	result, err := r.suite(t)
	if !errors.Is(err, tunnel.ErrUnreachable) {
		t.Fatalf("an unreachable tunnel = %v", err)
	}
	if strings.Contains(result.Error, "run.trycloudflare.com") || strings.Contains(result.Error, "hosted-token") ||
		!strings.Contains(result.Error, "[redacted tunnel host]") || !strings.Contains(result.Error, "[redacted VCS credential]") {
		t.Errorf("result.Error = %q; want the host and the credential each under its own label", result.Error)
	}
	if strings.Contains(result.Error, "[redacted VCS credential].trycloudflare") || strings.Contains(result.Error, "https://[redacted VCS credential]") {
		t.Errorf("result.Error = %q; the host carries the credential label", result.Error)
	}
	if !strings.Contains(r.out.String(), "::add-mask::run.trycloudflare.com\n") || !strings.Contains(r.out.String(), "::add-mask::https://run.trycloudflare.com\n") {
		t.Errorf("the job's log does not mask the host: %s", r.out.String())
	}
}
