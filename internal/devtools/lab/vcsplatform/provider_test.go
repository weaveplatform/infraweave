package vcsplatform_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/vcsplatform/vcsplatformtest"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// provider is a provider of the tests, over a Store, failing each step
// errs names.
type provider struct {
	spec  vcsplatform.Spec
	store *vcsplatformtest.Store
	errs  map[string]error
	// left is what Remaining reports beyond the store.
	left vcsplatform.Remaining
}

func newProvider() *provider {
	return &provider{
		spec: vcsplatform.Spec{
			Name: "hosted", Root: "hosted", Test: "TestE2EHostedLab", Delivery: vcsplatform.Tunnel,
			Prerequisites: []vcsplatform.Prerequisite{
				{Env: "LAB_HOSTED_ORGANIZATION", Setting: "VCS_HOSTED_ORGANIZATION"},
				{Env: "LAB_HOSTED_TOKEN", Setting: "VCS_HOSTED_TOKEN", Secret: true},
			},
		},
		store: &vcsplatformtest.Store{}, errs: map[string]error{},
	}
}

func (p *provider) Spec() vcsplatform.Spec                        { return p.spec }
func (p *provider) Check(context.Context, vcsplatform.Host) error { return p.errs["check"] }
func (p *provider) Start(context.Context, vcsplatform.Host) error { return p.errs["start"] }
func (p *provider) Stop(context.Context, vcsplatform.Host) error  { return p.errs["stop"] }
func (p *provider) Sweep(ctx context.Context, h vcsplatform.Host) ([]string, error) {
	if err := p.errs["sweep"]; err != nil {
		return nil, err
	}
	return vcsplatform.SweepStale(ctx, h, p.store.Repositories(), func(_ context.Context, name string) error {
		p.store.Delete(name)
		return nil
	})
}

func (p *provider) Environment(h vcsplatform.Host) (map[string]string, error) {
	if err := p.errs["environment"]; err != nil {
		return nil, err
	}
	return map[string]string{"TF_VAR_token": h.Getenv("LAB_HOSTED_TOKEN"), "SEED_USER": "lab", "SEED_TOKEN": h.Getenv("LAB_HOSTED_TOKEN")}, nil
}

func (p *provider) TestEnv(_ vcsplatform.Host, outputs map[string]string) (map[string]string, error) {
	if err := p.errs["testenv"]; err != nil {
		return nil, err
	}
	return vcsplatform.Outputs(outputs, nil)
}

func (p *provider) Remaining(ctx context.Context, h vcsplatform.Host, r vcsplatform.Readback) (vcsplatform.Remaining, error) {
	if err := p.errs["remaining"]; err != nil {
		return vcsplatform.Remaining{}, err
	}
	got, err := vcsplatform.ReadBack(ctx, h, r, func(_ context.Context, name string) (bool, error) {
		return p.store.Has(name), nil
	}, func(_ context.Context, name string) error {
		p.store.Delete(name)
		return nil
	})
	got.Repositories = append(got.Repositories, p.left.Repositories...)
	got.Hooks = append(got.Hooks, p.left.Hooks...)
	return got, err
}

// bridged is a provider in a container the run starts.
type bridged struct{ *provider }

func (bridged) Container(h vcsplatform.Host) string {
	return vcsplatform.ContainerName(h.Owner, "bridged")
}

func newBridged() bridged {
	p := newProvider()
	p.spec = vcsplatform.Spec{Name: "bridged", Root: "bridged", Test: "TestE2EBridgedLab", Delivery: vcsplatform.Bridge}
	return bridged{p}
}

// app is a provider whose hooks are an App's.
type app struct {
	*provider
	restored []string
}

func (a *app) Section(vcsplatform.Host) *deployment.GitHubApp {
	return &deployment.GitHubApp{ParkedURL: "https://parked.example.test/hook", Ready: "ready"}
}

func (a *app) Restore(_ context.Context, _ vcsplatform.Host, journals string) error {
	a.restored = append(a.restored, journals)
	return a.errs["restore"]
}

// api serves nothing: the providers of the tests reach their store
// directly.
type api struct{ *vcsplatformtest.Store }

func (api) ServeHTTP(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }

func TestUnitDeliveriesHaveNames(t *testing.T) {
	for d, want := range map[vcsplatform.Delivery]string{vcsplatform.Tunnel: "tunnel", vcsplatform.Bridge: "bridge", 0: "none"} {
		if d.String() != want {
			t.Errorf("%d = %s", d, d)
		}
	}
}

func TestUnitASpecTheRegistryCannotRunIsRefused(t *testing.T) {
	valid := newProvider().spec
	for name, change := range map[string]func(*vcsplatform.Spec){
		"name":     func(s *vcsplatform.Spec) { s.Name = "Hosted" },
		"root":     func(s *vcsplatform.Spec) { s.Root = "../hosted" },
		"test":     func(s *vcsplatform.Spec) { s.Test = "TestAccHosted" },
		"delivery": func(s *vcsplatform.Spec) { s.Delivery = 0 },
		"prerequisite": func(s *vcsplatform.Spec) {
			s.Prerequisites = []vcsplatform.Prerequisite{{Env: "lab_token", Setting: "X"}}
		},
	} {
		s := valid
		change(&s)
		p := newProvider()
		p.spec = s
		if _, err := vcsplatform.NewRegistry(p); !errors.Is(err, vcsplatform.ErrProvider) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnitTheRegistryRefusesProvidersThatClash(t *testing.T) {
	same := func(change func(*vcsplatform.Spec)) *provider {
		p := newProvider()
		change(&p.spec)
		return p
	}
	for name, other := range map[string]vcsplatform.Provider{
		"name": same(func(s *vcsplatform.Spec) { s.Root, s.Test = "other", "TestE2EOtherLab" }),
		"root": same(func(s *vcsplatform.Spec) { s.Name, s.Test = "other", "TestE2EOtherLab" }),
		"test": same(func(s *vcsplatform.Spec) { s.Name, s.Root = "other", "other" }),
	} {
		if _, err := vcsplatform.NewRegistry(newProvider(), other); !errors.Is(err, vcsplatform.ErrProvider) || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	tunnelled := newBridged()
	tunnelled.spec.Delivery = vcsplatform.Tunnel
	if _, err := vcsplatform.NewRegistry(tunnelled); !errors.Is(err, vcsplatform.ErrProvider) {
		t.Errorf("a container delivered through a tunnel = %v", err)
	}
	defer func() {
		if recover() == nil {
			t.Error("MustRegistry accepted a clash")
		}
	}()
	vcsplatform.MustRegistry(newProvider(), newProvider())
}

func TestUnitTheRegistryLooksUpItsProviders(t *testing.T) {
	r := vcsplatform.MustRegistry(newProvider(), newBridged())
	if !slices.Equal(r.Names(), []string{"hosted", "bridged"}) || len(r.Providers()) != 2 {
		t.Errorf("names %v", r.Names())
	}
	if _, err := r.Lookup("gitea"); !errors.Is(err, vcsplatform.ErrProvider) || !strings.Contains(err.Error(), "hosted, bridged") {
		t.Errorf("an unknown provider = %v", err)
	}
}

func TestUnitAdmitNamesEveryMissingSecret(t *testing.T) {
	s := newProvider().spec
	s.Prerequisites = append(s.Prerequisites, vcsplatform.Prerequisite{Env: "LAB_HOSTED_ORG", Setting: "VCS_HOSTED_ORG"})
	err := s.Admit(func(string) string { return " " }, nil)
	if !errors.Is(err, vcsplatform.ErrPrerequisite) || !strings.Contains(err.Error(), "VCS_HOSTED_TOKEN, VCS_HOSTED_ORG, which are not set") {
		t.Errorf("Admit = %v", err)
	}
}

func TestUnitOutputsNamesEveryEmptyVariable(t *testing.T) {
	_, err := vcsplatform.Outputs(map[string]string{"namespace": "lab"}, map[string]string{vcsplatform.EnvTestHost: ""})
	if !errors.Is(err, vcsplatform.ErrOutputs) ||
		!strings.Contains(err.Error(), vcsplatform.EnvTestHost+", "+vcsplatform.EnvTestOther+", "+vcsplatform.EnvTestRepository+" are empty") {
		t.Errorf("Outputs = %v", err)
	}
	if _, err := vcsplatform.Outputs(map[string]string{"namespace": "lab", "repository": "a"}, map[string]string{"other": "x"}); err == nil {
		t.Error("one empty output passed")
	}
}

func testHost(t *testing.T, client *http.Client) (vcsplatform.Host, *[]time.Duration) {
	t.Helper()
	var waits []time.Duration
	return vcsplatform.Host{
		Getenv: func(string) string { return "" }, Directory: t.TempDir(), Client: client, Now: time.Now,
		Wait: func(ctx context.Context, d time.Duration) error {
			waits = append(waits, d)
			return ctx.Err()
		},
	}, &waits
}

// A provider that deletes asynchronously still answers for a repository
// a while after its delete: the readback asks again until it is gone, and
// only one that outlives ReadbackBound remains. One that outlives its
// readback's delete fails the readback.
func TestUnitAReadbackWaitsForAnAsynchronousDelete(t *testing.T) {
	h, waits := testHost(t, nil)
	rb := vcsplatform.Readback{Repositories: vcsplatform.Names("1-run")[:1]}
	answers := 3
	got, err := vcsplatform.ReadBack(t.Context(), h, rb, func(context.Context, string) (bool, error) {
		answers--
		return answers >= 0, nil
	}, nil)
	if err != nil || !got.Absent() || len(*waits) != 3 {
		t.Errorf("a repository that answers three more reads = %+v, %v after %v", got, err, *waits)
	}
	*waits = nil
	var removed []string
	got, err = vcsplatform.ReadBack(t.Context(), h, rb, func(_ context.Context, name string) (bool, error) { return !slices.Contains(removed, name), nil },
		func(_ context.Context, name string) error { removed = append(removed, name); return nil })
	checks := int(vcsplatform.ReadbackBound / vcsplatform.ReadbackInterval)
	if err != nil || !slices.Equal(got.Repositories, rb.Repositories) || !slices.Equal(removed, rb.Repositories) || len(*waits) != checks-1 {
		t.Errorf("a repository that outlives the bound = %+v, %v, removed %v after %d waits", got, err, removed, len(*waits))
	}
	*waits = nil
	removed = nil
	got, err = vcsplatform.ReadBack(t.Context(), h, rb, func(context.Context, string) (bool, error) { return true, nil },
		func(_ context.Context, name string) error { removed = append(removed, name); return nil })
	if !errors.Is(err, vcsplatform.ErrAPI) || !strings.Contains(err.Error(), "still answers after the readback deleted it") ||
		!slices.Equal(got.Repositories, rb.Repositories) || !slices.Equal(removed, rb.Repositories) || len(*waits) != 2*(checks-1) {
		t.Errorf("a repository that outlives its delete = %+v, %v, removed %v after %d waits", got, err, removed, len(*waits))
	}
}

func TestUnitAnAPICallFailsWithoutTheAnswersBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/text":
			_, _ = w.Write([]byte("token=secret"))
		case "/forbidden":
			http.Error(w, "token=secret", http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	h, _ := testHost(t, server.Client())
	var v map[string]string
	_, err := vcsplatform.Call(t.Context(), h, vcsplatform.Request{Method: http.MethodGet, URL: server.URL + "/text?q=1", Decode: &v})
	if !errors.Is(err, vcsplatform.ErrAPI) || strings.Contains(err.Error(), "secret") || strings.Contains(err.Error(), "q=1") {
		t.Errorf("an answer that is not JSON = %v", err)
	}
	if _, err := vcsplatform.Call(t.Context(), h, vcsplatform.Request{Method: "BAD METHOD", URL: server.URL}); !errors.Is(err, vcsplatform.ErrAPI) {
		t.Errorf("a request that cannot be made = %v", err)
	}
	if _, err := vcsplatform.Exists(t.Context(), h, server.URL+"/forbidden", vcsplatform.Bearer("t")); !errors.Is(err, vcsplatform.ErrAPI) ||
		strings.Contains(err.Error(), "secret") || !strings.Contains(err.Error(), "HTTP 403") {
		t.Errorf("Exists on a 403 = %v", err)
	}
	if err := vcsplatform.Delete(t.Context(), h, server.URL+"/forbidden", vcsplatform.Basic("u", "p")); !errors.Is(err, vcsplatform.ErrAPI) {
		t.Errorf("Delete on a 403 = %v", err)
	}
	if err := vcsplatform.Expect(vcsplatform.Request{Method: http.MethodGet, URL: "https://x.test/a?b"}, http.StatusCreated, http.StatusOK, http.StatusCreated); err != nil {
		t.Error(err)
	}
	h.Client = nil
	if found, err := vcsplatform.Exists(t.Context(), h, server.URL+"/gone", nil); found || err != nil {
		t.Errorf("Exists on a 404 with the default client = %v, %v", found, err)
	}
}

func TestUnitAnAPICallRetriesAFailedConnection(t *testing.T) {
	server := httptest.NewServer(http.NotFoundHandler())
	url := server.URL
	server.Close()
	h, waits := testHost(t, nil)
	_, err := vcsplatform.Call(t.Context(), h, vcsplatform.Request{Method: http.MethodGet, URL: url})
	if !errors.Is(err, vcsplatform.ErrAPI) || !strings.Contains(err.Error(), "failed 4 times") || len(*waits) != 3 {
		t.Errorf("a closed server = %v after %v", err, *waits)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := vcsplatform.Delete(ctx, h, url, nil); !errors.Is(err, vcsplatform.ErrAPI) {
		t.Errorf("a cancelled call = %v", err)
	}
	h.Wait = func(context.Context, time.Duration) error { return context.Canceled }
	if _, err := vcsplatform.Exists(t.Context(), h, url, nil); !errors.Is(err, context.Canceled) {
		t.Errorf("a wait that ends = %v", err)
	}
}

var errStep = errors.New("the step fails")

func TestUnitASweepAndAReadbackStopAtAFailure(t *testing.T) {
	h, _ := testHost(t, nil)
	old := vcsplatform.RepositoryPrefix + "1-run"
	swept, err := vcsplatform.SweepStale(t.Context(), h, []string{"unrelated", old}, func(context.Context, string) error { return errStep })
	if !errors.Is(err, errStep) || len(swept) != 0 {
		t.Errorf("a sweep whose delete fails = %v, %v", swept, err)
	}
	if vcsplatform.Stale(vcsplatform.RepositoryPrefix+"99999999999999999999-run", time.Now()) {
		t.Error("an unparsable time is stale")
	}
	rb := vcsplatform.Readback{Repositories: vcsplatform.Names("1-run")}
	if _, err := vcsplatform.ReadBack(t.Context(), h, rb, func(context.Context, string) (bool, error) { return false, errStep }, nil); !errors.Is(err, errStep) {
		t.Errorf("a readback that cannot read = %v", err)
	}
	got, err := vcsplatform.ReadBack(t.Context(), h, rb, func(context.Context, string) (bool, error) { return true, nil },
		func(context.Context, string) error { return errStep })
	if !errors.Is(err, errStep) || !slices.Equal(got.Repositories, rb.Repositories[:1]) {
		t.Errorf("a readback that cannot delete = %v, %v", got, err)
	}
	removed := false
	if _, err := vcsplatform.ReadBack(t.Context(), h, rb, func(context.Context, string) (bool, error) {
		if removed {
			return false, errStep
		}
		return true, nil
	}, func(context.Context, string) error { removed = true; return nil }); !errors.Is(err, errStep) {
		t.Errorf("a readback that cannot read back its delete = %v", err)
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := vcsplatform.ReadBack(ended, h, rb, func(context.Context, string) (bool, error) { return true, nil }, nil); !errors.Is(err, vcsplatform.ErrAPI) {
		t.Errorf("a readback whose wait ends = %v", err)
	}
	if (vcsplatform.Remaining{Purged: []string{"x"}}).Absent() != true || (vcsplatform.Remaining{Hooks: []string{"x"}}).Absent() {
		t.Error("Absent counts what the readback purged, or misses a hook")
	}
}

func TestUnitContainersAreTheOwnersAndGoAway(t *testing.T) {
	e := &vcsplatformtest.Events{}
	cmds := vcsplatformtest.NewCommands(t, api{&vcsplatformtest.Store{}}, e, false)
	h, _ := testHost(t, nil)
	h.Owner, h.Docker, h.Commands = "iw-lab-test", "docker", cmds
	name := vcsplatform.ContainerName(h.Owner, "bridged")
	if err := vcsplatform.RemoveContainer(t.Context(), h, name); err != nil {
		t.Errorf("removing no container = %v", err)
	}
	if err := vcsplatform.RunContainer(t.Context(), h, name, "image", []string{"SECRET=x"}, "-e", "SECRET"); err != nil {
		t.Fatal(err)
	}
	if run := cmds.Ran("docker")[1]; !slices.Contains(run.Args, "io.infraweave.lab.owner=iw-lab-test") || slices.Contains(run.Args, "SECRET=x") {
		t.Errorf("docker run %v", run.Args)
	}
	if gw, err := vcsplatform.Gateway(t.Context(), h, name); err != nil || gw != "172.17.0.1" {
		t.Errorf("Gateway = %q, %v", gw, err)
	}
	if logs := vcsplatform.Logs(t.Context(), h, name); logs != "" {
		t.Errorf("logs %q", logs)
	}
	if err := vcsplatform.RemoveContainer(t.Context(), h, name); err != nil || len(cmds.Running()) != 0 {
		t.Errorf("RemoveContainer = %v, running %v", err, cmds.Running())
	}
	cmds.Gateway = ""
	if _, err := vcsplatform.Gateway(t.Context(), h, name); !errors.Is(err, vcsplatform.ErrContainer) {
		t.Errorf("no gateway = %v", err)
	}
	cmds.Fail["docker inspect"], cmds.Fail["docker logs"], cmds.Fail["docker ps"] = 1, 1, 1
	if _, err := vcsplatform.Gateway(t.Context(), h, name); !errors.Is(err, vcsplatform.ErrContainer) {
		t.Errorf("a failed inspect = %v", err)
	}
	if logs := vcsplatform.Logs(t.Context(), h, name); logs != "" {
		t.Errorf("failed logs %q", logs)
	}
	if err := vcsplatform.RemoveContainer(t.Context(), h, name); !errors.Is(err, vcsplatform.ErrContainer) {
		t.Errorf("a failed ps = %v", err)
	}
}

// sticky is a Docker whose container survives docker rm, or whose rm or
// second ps fails.
type sticky struct {
	ps   int
	fail string
}

func (s *sticky) Start(spec command.Spec) (command.Process, error) {
	out := spec.Stdout
	switch spec.Args[0] {
	case "ps":
		s.ps++
		if s.fail == "ps" && s.ps == 2 {
			return exited(1), nil
		}
		_, _ = out.Write([]byte("abc\n"))
	case "rm":
		if s.fail == "rm" {
			return exited(1), nil
		}
	}
	return exited(0), nil
}

// exited is a process that exited with its code.
type exited int

func (e exited) Done() <-chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

func (e exited) Wait() error {
	if e != 0 {
		return &command.ExitError{Code: int(e)}
	}
	return nil
}

func (exited) Terminate(time.Duration, time.Duration) error { return nil }

func TestUnitAContainerThatSurvivesItsRemovalFails(t *testing.T) {
	for _, fail := range []string{"", "rm", "ps"} {
		h, _ := testHost(t, nil)
		h.Docker, h.Commands = "docker", &sticky{fail: fail}
		err := vcsplatform.RemoveContainer(t.Context(), h, "c")
		if !errors.Is(err, vcsplatform.ErrContainer) || fail == "" && !strings.Contains(err.Error(), "remains") {
			t.Errorf("%q: %v", fail, err)
		}
	}
}

func TestUnitPollNamesWhatItLastSaw(t *testing.T) {
	h, _ := testHost(t, nil)
	if err := vcsplatform.Poll(t.Context(), h, time.Minute, time.Second, "ready", func(context.Context) (bool, string, error) {
		return false, "", errStep
	}); !errors.Is(err, errStep) {
		t.Errorf("a check that fails = %v", err)
	}
	err := vcsplatform.Poll(t.Context(), h, 3*time.Second, time.Second, "ready", func(context.Context) (bool, string, error) {
		return false, "starting", nil
	})
	if !errors.Is(err, vcsplatform.ErrContainer) || !strings.Contains(err.Error(), "ready within 3s: starting") {
		t.Errorf("a check that never passes = %v", err)
	}
	if len(vcsplatform.Token(4)) != 8 {
		t.Error("Token is not hexadecimal")
	}
}

func TestUnitTheRunsCAJoinsTheSystemRoots(t *testing.T) {
	dir := t.TempDir()
	if err := pki.Issue(filepath.Join(dir, "pki")); err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(dir, "pki", pki.CA)
	roots := filepath.Join(dir, "roots.pem")
	if err := os.WriteFile(roots, []byte("system\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	getenv := func(k string) string {
		if k == "LAB_CA_BUNDLE" {
			return roots
		}
		return ""
	}
	bundle := filepath.Join(dir, "bundle.pem")
	if err := vcsplatform.Bundle(getenv, ca, bundle); err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, bundle)
	if err != nil || !strings.HasPrefix(string(raw), "system\n\n-----BEGIN CERTIFICATE-----") {
		t.Errorf("bundle %q, %v", raw, err)
	}
	if err := vcsplatform.Bundle(getenv, filepath.Join(dir, "none.pem"), filepath.Join(dir, "b2.pem")); !errors.Is(err, vcsplatform.ErrContainer) {
		t.Errorf("no CA = %v", err)
	}
	missing := func(string) string { return filepath.Join(dir, "none.pem") }
	if err := vcsplatform.Bundle(missing, ca, filepath.Join(dir, "b3.pem")); !errors.Is(err, vcsplatform.ErrContainer) {
		t.Errorf("no system roots = %v", err)
	}
	if found, err := vcsplatform.SystemRoots(func(string) string { return "" }); err == nil && found == "" || err != nil && !errors.Is(err, vcsplatform.ErrContainer) {
		t.Errorf("SystemRoots = %q, %v", found, err)
	}
	h, _ := testHost(t, nil)
	h.Client = nil
	trusting, err := vcsplatform.Trusting(h, ca)
	if err != nil || trusting.Client == nil {
		t.Errorf("Trusting = %v", err)
	}
	if again, err := vcsplatform.Trusting(trusting, "/none"); err != nil || again.Client != trusting.Client {
		t.Errorf("a host with a client = %v", err)
	}
	if _, err := vcsplatform.Trusting(h, roots); !errors.Is(err, vcsplatform.ErrContainer) {
		t.Errorf("a CA file without a certificate = %v", err)
	}
	if _, err := vcsplatform.Trusting(h, filepath.Join(dir, "none.pem")); !errors.Is(err, vcsplatform.ErrContainer) {
		t.Errorf("no CA file = %v", err)
	}
}

func TestUnitAMountHoldsCopiesTheContainerCanRead(t *testing.T) {
	dir := t.TempDir()
	from := filepath.Join(dir, "key.pem")
	if err := os.WriteFile(from, []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	mount, err := vcsplatform.Mounted(dir, map[string]string{from: "server.pem"})
	if err != nil {
		t.Fatal(err)
	}
	copied := filepath.Join(mount, "server.pem")
	if raw, err := repofiles.Read(t, copied); err != nil || string(raw) != "key" {
		t.Errorf("the copy holds %q, %v", raw, err)
	}
	// Windows keeps no group or other bits; a container mounts it as it is.
	if info, err := os.Stat(copied); runtime.GOOS != "windows" && (err != nil || info.Mode().Perm() != 0o644) {
		t.Errorf("the copy %v, %v", info, err)
	}
	if _, err := vcsplatform.Mounted(dir, nil); !errors.Is(err, vcsplatform.ErrContainer) {
		t.Errorf("a second mount = %v", err)
	}
	if _, err := vcsplatform.Mounted(t.TempDir(), map[string]string{filepath.Join(dir, "none"): "x"}); !errors.Is(err, vcsplatform.ErrContainer) {
		t.Errorf("a missing file = %v", err)
	}
}
