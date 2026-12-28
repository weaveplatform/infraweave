package harness

import (
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cucumber/godog"
	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/spacekinds"
)

// deployedAPI models the public API a deployed target reaches: the token
// exchange, the spaces, stacks and integrations collections and a key's role
// bindings.
type deployedAPI struct {
	mu sync.Mutex
	// kept are the members by collection; undeletable never goes.
	kept        map[string][]string
	undeletable string
	deletes     []string
	// isolated is a token whose members no other token finds, as another
	// organization's; isolatedBy are the members it created.
	isolated   string
	isolatedBy []string
}

// hidden reports whether r may not see the member id of c: one the
// isolated token created, read with another token.
func (a *deployedAPI) hidden(r *http.Request, c, id string) bool {
	return a.isolated != "" && slices.Contains(a.isolatedBy, c+"/"+id) && r.Header.Get("Authorization") != "Bearer "+a.isolated
}

func (a *deployedAPI) router() http.Handler {
	r := chi.NewRouter()
	r.Post("/api/v1/auth/token", func(w http.ResponseWriter, r *http.Request) {
		var key struct {
			ID     string `json:"id"`
			Secret string `json:"secret"`
		}
		if json.NewDecoder(r.Body).Decode(&key) != nil || key.Secret != "secret-"+key.ID {
			http.Error(w, `{"status":401}`, http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`{"jwt":"token-` + key.ID + `"}`))
	})
	r.Get("/api/v1/api-keys/{key}/api-key-role-bindings", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	})
	r.Get("/api/v1/{collection}", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		type item struct {
			ID          string  `json:"id"`
			Name        string  `json:"name"`
			ParentSpace *string `json:"parentSpace"`
		}
		var items []item
		root := "top"
		if chi.URLParam(r, "collection") == "spaces" {
			items = append(items, item{ID: root, Name: root}, item{ID: "legacy", Name: "legacy", ParentSpace: &root})
		}
		for _, id := range a.kept[chi.URLParam(r, "collection")] {
			items = append(items, item{ID: id, Name: id, ParentSpace: &root})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
	})
	r.Post("/api/v1/{collection}/search", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		ids := a.kept[chi.URLParam(r, "collection")]
		edges := make([]map[string]any, 0, len(ids))
		for _, id := range ids {
			edges = append(edges, map[string]any{"node": map[string]string{"id": id}})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"edges": edges})
	})
	r.Post("/api/v1/{collection}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name string `json:"name"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		a.mu.Lock()
		defer a.mu.Unlock()
		c := chi.URLParam(r, "collection")
		a.kept[c] = append(a.kept[c], body.Name)
		if a.isolated != "" && r.Header.Get("Authorization") == "Bearer "+a.isolated {
			a.isolatedBy = append(a.isolatedBy, c+"/"+body.Name)
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"id": body.Name})
	})
	r.Get("/api/v1/{collection}/{id}", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		c, id := chi.URLParam(r, "collection"), chi.URLParam(r, "id")
		if !slices.Contains(a.kept[c], id) || a.hidden(r, c, id) {
			http.Error(w, `{"status":404}`, http.StatusNotFound)
		}
	})
	r.Delete("/api/v1/{collection}/{id}", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		c, id := chi.URLParam(r, "collection"), chi.URLParam(r, "id")
		if a.hidden(r, c, id) {
			http.Error(w, `{"status":404}`, http.StatusNotFound)
			return
		}
		a.deletes = append(a.deletes, c+"/"+id)
		if id != a.undeletable {
			a.kept[c] = slices.DeleteFunc(a.kept[c], func(k string) bool { return k == id })
		}
	})
	return r
}

// deployedFixture is a deployed target of an API of api, with the home
// and member tenants.
func deployedFixture(t *testing.T, api *deployedAPI) *Deployed {
	t.Helper()
	srv := httptest.NewTLSServer(api.router())
	t.Cleanup(srv.Close)
	tenants := map[string]Tenant{}
	for _, name := range []string{accountAdminName, noRoleName} {
		tenants[name] = Tenant{Key: name + "-key", secret: "secret-" + name + "-key"}
	}
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	d, err := newDeployed(srv.URL+"/", ca, tenants)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func deployedWorld(t *testing.T, d *Deployed) *World {
	t.Helper()
	w := newWorld(&Suite{target: d})
	if err := d.begin(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestUnitTheProcessTargetKeepsNamesAsWritten(t *testing.T) {
	w := newWorld(&Suite{target: Process})
	if err := Process.begin(t.Context(), w); err != nil || Process.end(t.Context(), w) != nil {
		t.Fatal(err)
	}
	if w.IDs[PrefixID] != "" || w.IDs[SpaceID] != "acme" || w.IDs[TopID] != "acme" || w.IDs[noRoleName+keyID] != NoRole.Key {
		t.Errorf("the process target's names = %v", w.IDs)
	}
	if w.Deployed() || w.Origin() != PublicURL || Process.Name() != capabilityprofile.TargetProcess {
		t.Error("the process target reads as deployed")
	}
	if _, err := Process.tenant(t.Context(), w, "nobody"); !errors.Is(err, ErrStep) {
		t.Errorf("an unknown tenant: %v", err)
	}
	if got := (&World{}).target(); got != Process {
		t.Errorf("a World of no suite targets %v", got)
	}
}

func TestUnitADeployedTargetGivesEveryServerStepTheDeployedServer(t *testing.T) {
	d := deployedFixture(t, &deployedAPI{kept: map[string][]string{}})
	w := deployedWorld(t, d)
	if !strings.HasPrefix(w.IDs[PrefixID], scenarioPrefix) || w.IDs[SpaceID] != "top" || w.IDs[TopID] != "top" || w.IDs[noRoleName+keyID] != noRoleName+"-key" {
		t.Errorf("the deployed target's names = %v", w.IDs)
	}
	if err := w.TwoReplicas(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(w.Servers) != 2 || w.Servers[0].URL != d.URL || w.Base("B") != d.URL || w.APIs[0] != w.APIs[1] ||
		w.APITokens[1] != "token-"+accountAdminName+"-key" {
		t.Errorf("servers %v, APIs %v, tokens %v; want the deployed server twice", w.Servers, w.APIs, w.APITokens)
	}
	if !w.Deployed() || w.Origin() != d.URL || d.Name() != capabilityprofile.TargetDeployed {
		t.Error("the deployed target reads as the process target")
	}
	if err := w.Servers[0].Stop(t.Context()); err != nil || w.Servers[0].Evidence(t.TempDir()) != nil {
		t.Errorf("stopping the deployed server: %v", err)
	}
	m, err := w.Tenant(t.Context(), noRoleName)
	if err != nil || m.Key != noRoleName+"-key" || m.Secret() != "secret-"+noRoleName+"-key" {
		t.Errorf("the noRole tenant = %+v, %v", m, err)
	}
	if _, err := w.Tenant(t.Context(), otherOrgName); !errors.Is(err, ErrStep) {
		t.Errorf("a tenant onboarding did not create: %v", err)
	}
}

func TestUnitADeployedTargetRefusesWhatOnlyTheProcessTargetGives(t *testing.T) {
	d := deployedFixture(t, &deployedAPI{kept: map[string][]string{}})
	w := deployedWorld(t, d)
	if err := w.Start(t.Context(), nil); err != nil {
		t.Fatalf("a server of no budget: %v", err)
	}
	ctx := t.Context()
	_, launchErr := w.Launch(ctx, "scheduler", nil)
	_, sendErr := w.Send(ctx, http.MethodGet, "admin", "/livez")
	_, browserErr := w.BrowserDo(ctx, "A", http.MethodGet, "/api/v1/viewer", "", nil)
	_, queryErr := w.Query(ctx, "SELECT 1")
	_, querierErr := w.Querier(ctx)
	for what, err := range map[string]error{
		"a budget":           w.Start(ctx, map[string]any{"standard": map[string]any{"burst": 1}}),
		"another mode":       launchErr,
		"the admin listener": sendErr,
		"the browser":        browserErr,
		"the database":       queryErr,
		"its querier":        querierErr,
	} {
		if !errors.Is(err, ErrProcessOnly) {
			t.Errorf("%s on a deployed target: %v", what, err)
		}
	}
	w.Settings["auth"] = map[string]any{}
	if _, err := w.StartServer(ctx, nil); !errors.Is(err, ErrProcessOnly) {
		t.Errorf("a server of the scenario's settings: %v", err)
	}
}

// fixtureFake is a fake whose tags did or did not start it.
type fixtureFake struct {
	settings map[string]any
	err      error
}

func (f fixtureFake) VCS(context.Context, *World) (map[string]any, []byte, error) {
	return f.settings, nil, f.err
}

func (fixtureFake) Stop() {}

func TestUnitADeployedTargetRefusesOnlyTheFakesAScenarioStarts(t *testing.T) {
	d := deployedFixture(t, &deployedAPI{kept: map[string][]string{}})
	w := deployedWorld(t, d)
	w.Fakes = []Fake{fixtureFake{}}
	if _, err := w.StartServer(t.Context(), nil); err != nil {
		t.Fatalf("a fake no tag started: %v", err)
	}
	w.Fakes = []Fake{fixtureFake{settings: map[string]any{"gitlab": map[string]any{}}}}
	if _, err := w.StartServer(t.Context(), nil); !errors.Is(err, ErrProcessOnly) {
		t.Errorf("a fake the scenario started: %v", err)
	}
	broken := errors.New("fake")
	w.Fakes = []Fake{fixtureFake{err: broken}}
	if _, err := w.StartServer(t.Context(), nil); !errors.Is(err, broken) {
		t.Errorf("a fake that fails: %v", err)
	}
}

func TestUnitADeployedTargetDeletesWhatAScenarioCreatedNewestFirst(t *testing.T) {
	api := &deployedAPI{kept: map[string][]string{}}
	d := deployedFixture(t, api)
	w := deployedWorld(t, d)
	if err := w.TwoReplicas(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.Tokens["h"] = w.APITokens[0]
	for _, send := range []struct{ path, body string }{
		{"/api/v1/spaces", `{"name":"{prefix}team"}`},
		{"/api/v1/gitlab-integrations", `{"name":"{prefix}lab"}`},
		{"/api/v1/named-webhooks-integrations", `{"name":"{prefix}hook"}`},
		{"/api/v1/stacks", `{"name":"{prefix}infra"}`},
		{"/api/v1/spaces/x", `{"name":"not a collection"}`},
	} {
		if err := w.SendAs(t.Context(), `token "h"`, http.MethodPost, send.path, send.body, "B"); err != nil {
			t.Fatal(err)
		}
	}
	prefix := w.IDs[PrefixID]
	if got, want := paths(w.created()), []string{
		"/api/v1/spaces/" + prefix + "team", "/api/v1/gitlab-integrations/" + prefix + "lab",
		"/api/v1/named-webhooks-integrations/" + prefix + "hook", "/api/v1/stacks/" + prefix + "infra",
	}; !slices.Equal(got, want) {
		t.Errorf("created %v; want %v", got, want)
	}
	left, err := d.Leftovers(t.Context())
	if err != nil || len(left) != 3 {
		t.Errorf("before cleanup, leftovers %v, %v", left, err)
	}
	if err := d.end(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if want := []string{
		"stacks/" + prefix + "infra",
		"named-webhooks-integrations/" + prefix + "hook",
		"gitlab-integrations/" + prefix + "lab",
		"spaces/" + prefix + "team",
	}; !slices.Equal(
		api.deletes,
		want,
	) {
		t.Errorf("deleted %v; want %v", api.deletes, want)
	}
	if left, err := d.Leftovers(t.Context()); err != nil || len(left) != 0 {
		t.Errorf("after cleanup, leftovers %v, %v", left, err)
	}
}

// paths are the API paths of created.
func paths(created []createdResource) []string {
	out := make([]string, 0, len(created))
	for _, r := range created {
		out = append(out, r.path)
	}
	return out
}

// A member another organization's tenant created is not found by the home
// key, so cleanup deletes it with its creator's token and reads it back
// gone through that token.
func TestUnitADeployedCleanupDeletesAnotherTenantsMemberWithItsCreatorsToken(t *testing.T) {
	api := &deployedAPI{kept: map[string][]string{}, isolated: "token-" + noRoleName + "-key"}
	d := deployedFixture(t, api)
	w := deployedWorld(t, d)
	if err := w.TwoReplicas(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.Tokens["h"], w.Tokens["b"] = w.APITokens[0], api.isolated
	for _, send := range []struct{ token, path, body string }{
		{"h", "/api/v1/spaces", `{"name":"{prefix}home"}`},
		{"b", "/api/v1/worker-pools", `{"name":"{prefix}business"}`},
	} {
		if err := w.SendAs(t.Context(), `token "`+send.token+`"`, http.MethodPost, send.path, send.body, "A"); err != nil {
			t.Fatal(err)
		}
	}
	if got := w.created(); len(got) != 2 || got[0].token != w.homeToken || got[1].token != api.isolated {
		t.Fatalf("created %+v", got)
	}
	if err := d.end(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	prefix := w.IDs[PrefixID]
	if want := []string{"worker-pools/" + prefix + "business", "spaces/" + prefix + "home"}; !slices.Equal(api.deletes, want) {
		t.Errorf("deleted %v; want %v", api.deletes, want)
	}
	if len(api.kept["worker-pools"]) != 0 || len(api.kept["spaces"]) != 0 {
		t.Errorf("cleanup left %v", api.kept)
	}
}

func TestUnitADeployedCleanupThatLeavesAResourceFails(t *testing.T) {
	api := &deployedAPI{kept: map[string][]string{}, undeletable: "stuck"}
	d := deployedFixture(t, api)
	w := deployedWorld(t, d)
	if _, err := w.StartServer(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := w.API.Do(t.Context(), http.MethodPost, "/api/v1/spaces", map[string]string{"name": "stuck"}); err != nil {
		t.Fatal(err)
	}
	if err := d.end(t.Context(), w); !errors.Is(err, ErrStep) || !strings.Contains(err.Error(), "left /api/v1/spaces/stuck behind") {
		t.Errorf("a cleanup that leaves a space: %v", err)
	}
	orphan := deployedWorld(t, d)
	orphan.create("/api/v1/spaces/x", "")
	if err := d.end(t.Context(), orphan); !errors.Is(err, ErrStep) {
		t.Errorf("a scenario that created without a token: %v", err)
	}
}

func TestUnitNewDeployedRefusesAnUnusableDeployment(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string, mode os.FileMode) string {
		f := filepath.Join(dir, name)
		if err := os.WriteFile(f, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		return f
	}
	good := write("good.json", `{"id":"k","secret":"s"}`, 0o600)
	for name, tc := range map[string]struct {
		url   string
		roots string
		files map[string]string
	}{
		"plain HTTP":    {"http://infraweave.test", "", map[string]string{accountAdminName: good}},
		"no host":       {"https://", "", map[string]string{accountAdminName: good}},
		"no admin key":  {"https://infraweave.test", "", map[string]string{noRoleName: good}},
		"no CA":         {"https://infraweave.test", "not a certificate", map[string]string{accountAdminName: good}},
		"absent file":   {"https://infraweave.test", "", map[string]string{accountAdminName: filepath.Join(dir, "absent")}},
		"shared file":   {"https://infraweave.test", "", map[string]string{accountAdminName: write("shared.json", `{"id":"k","secret":"s"}`, 0o644)}},
		"no secret":     {"https://infraweave.test", "", map[string]string{accountAdminName: write("bare.json", `{"id":"k"}`, 0o600)}},
		"unknown field": {"https://infraweave.test", "", map[string]string{accountAdminName: write("extra.json", `{"id":"k","secret":"s","x":1}`, 0o600)}},
	} {
		if _, err := NewDeployed(t, tc.url, []byte(tc.roots), tc.files); !errors.Is(err, deployment.ErrManifest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	d, err := NewDeployed(t, "https://infraweave.test:8443/", nil, map[string]string{accountAdminName: good})
	if !ownerOnlyFiles {
		if !errors.Is(err, deployment.ErrManifest) {
			t.Errorf("Windows has no owner-only mode, yet a key file was read: %v", err)
		}
		return
	}
	if err != nil || d.URL != "https://infraweave.test:8443" || d.Tenants[accountAdminName].Secret() != "s" {
		t.Errorf("a usable deployment: %+v, %v", d, err)
	}
}

// ownerOnlyFiles is whether the file system reports an owner-only mode,
// which every key file needs.
var ownerOnlyFiles = runtime.GOOS != "windows"

func TestUnitATopSpaceTheHomeKeyCannotReadFailsTheScenario(t *testing.T) {
	r := chi.NewRouter()
	r.Post("/api/v1/auth/token", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"jwt":"t"}`)) })
	r.Get("/api/v1/spaces", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"items":[]}`)) })
	srv := httptest.NewTLSServer(r)
	t.Cleanup(srv.Close)
	tenants := map[string]Tenant{accountAdminName: {Key: "k", secret: "s"}}
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	d, err := newDeployed(srv.URL, ca, tenants)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.begin(t.Context(), newWorld(&Suite{target: d})); !errors.Is(err, ErrStep) {
		t.Errorf("no top space: %v", err)
	}
	untrusted, err := newDeployed(srv.URL, nil, tenants)
	if err != nil {
		t.Fatal(err)
	}
	if err := untrusted.begin(t.Context(), newWorld(&Suite{target: untrusted})); err == nil || !strings.Contains(err.Error(), "certificate") {
		t.Errorf("a certificate no root verifies: %v", err)
	}
}

func TestUnitADeployedTargetCreatesInTheRunSpaceItsManifestNames(t *testing.T) {
	r := chi.NewRouter()
	r.Post("/api/v1/auth/token", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"jwt":"t"}`)) })
	r.Get("/api/v1/spaces", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"items":[{"id":"top","parentSpace":null},{"id":"run-space","parentSpace":"top"}]}`))
	})
	srv := httptest.NewTLSServer(r)
	t.Cleanup(srv.Close)
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	d, err := newDeployed(srv.URL, ca, map[string]Tenant{accountAdminName: {Key: "k", secret: "s"}})
	if err != nil {
		t.Fatal(err)
	}
	d.RunSpace = "run-space"
	w := newWorld(&Suite{target: d})
	if err := d.begin(t.Context(), w); err != nil || w.IDs[SpaceID] != "run-space" || w.IDs[TopID] != "top" {
		t.Errorf("{space} = %q, {top} = %q, %v; want the run space and the top space", w.IDs[SpaceID], w.IDs[TopID], err)
	}
}

func TestUnitALabRunTargetsWhatItsSuiteFileNames(t *testing.T) {
	process := capabilityprofile.Definition{Name: "core", Target: capabilityprofile.TargetProcess}
	deployed := capabilityprofile.Definition{Name: "deployed", Target: capabilityprofile.TargetDeployed}
	if got, err := labTarget(t, &deployment.Manifest{}, process); err != nil || got != Process {
		t.Errorf("a process suite: %v, %v", got, err)
	}
	if _, err := labTarget(t, &deployment.Manifest{}, deployed); !errors.Is(err, deployment.ErrManifest) || !strings.Contains(err.Error(), "platform") {
		t.Errorf("a deployed suite whose run deployed no platform: %v", err)
	}
	dir := t.TempDir()
	key := filepath.Join(dir, "admin.json")
	if err := os.WriteFile(key, []byte(`{"id":"k","secret":"s"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	srv.Close()
	ca := filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	m := &deployment.Manifest{
		Platform: &deployment.Platform{
			PublicURL: "https://infraweave.test", CAFile: ca, KeyFiles: map[string]string{accountAdminName: key}, RunSpace: "run-space",
		},
	}
	got, err := labTarget(t, m, deployed)
	if d, ok := got.(*Deployed); ownerOnlyFiles && (err != nil || !ok || d.URL != "https://infraweave.test" || d.RunSpace != "run-space") {
		t.Errorf("a deployed suite: %v, %v", got, err)
	}
	if !ownerOnlyFiles && !errors.Is(err, deployment.ErrManifest) {
		t.Errorf("Windows has no owner-only mode, yet a key file was read: %v", err)
	}
	m.Platform.CAFile = filepath.Join(dir, "absent.pem")
	if _, err := labTarget(t, m, deployed); !errors.Is(err, deployment.ErrManifest) {
		t.Errorf("an absent certificate authority: %v", err)
	}
	if got, err := LabTarget(t, &deployment.Manifest{CapabilityProfile: "local-machine/product-feature-acceptance"}); err != nil || got != Process {
		t.Errorf("the core suite's run: %v, %v", got, err)
	}
	if _, err := LabTarget(t, &deployment.Manifest{CapabilityProfile: "absent"}); !errors.Is(err, deployment.ErrManifest) {
		t.Errorf("a suite the catalog lacks: %v", err)
	}
}

func TestUnitProcessOnlyStepsAreNamedWhereAScenarioUsesThem(t *testing.T) {
	area := func(sc *godog.ScenarioContext, _ *World) {
		ProcessOnly(sc, `^the scenario's database holds a fixture$`, func() error { return nil })
		sc.Step(`^the API answers$`, func() error { return nil })
	}
	areas := []func(*godog.ScenarioContext, *World){area}
	if steps := ProcessOnlySteps(areas); !slices.Contains(steps, `^the scenario's database holds a fixture$`) ||
		slices.Contains(steps, `^the API answers$`) {
		t.Errorf("the process-only steps %v", steps)
	}
	dir := t.TempDir()
	feature := "Feature: fixture\n\n  @a\n  Scenario: Seeded\n    Given the scenario's database holds a fixture\n    Then the API answers\n\n" +
		"  @b\n  Scenario: Public\n    Then the API answers\n"
	if err := os.WriteFile(filepath.Join(dir, "fixture.feature"), []byte(feature), 0o600); err != nil {
		t.Fatal(err)
	}
	uses, err := ProcessOnlyUses([]string{dir}, "", areas)
	if err != nil || len(uses) != 1 || uses[0].Scenario != "Seeded" || uses[0].Step != "the scenario's database holds a fixture" {
		t.Fatalf("uses %v, %v", uses, err)
	}
	if uses, err := ProcessOnlyUses([]string{dir}, "@b", areas); err != nil || len(uses) != 0 {
		t.Errorf("a selection of the public scenario: %v, %v", uses, err)
	}
	if err := refusalError(uses); !errors.Is(err, ErrProcessOnly) ||
		!strings.Contains(err.Error(), `scenario "Seeded" uses the process-only step "the scenario's database holds a fixture"`) {
		t.Errorf("the refusal: %v", err)
	}
	if _, err := ProcessOnlyUses([]string{filepath.Join(dir, "absent")}, "", areas); err == nil {
		t.Error("features that do not exist were read")
	}
}

func TestUnitALedgerKeepsTheAnswerItRecords(t *testing.T) {
	api := &deployedAPI{kept: map[string][]string{}}
	d := deployedFixture(t, api)
	w := deployedWorld(t, d)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, d.URL+"/api/v1/contexts",
		strings.NewReader(`{"name":"ctx"}`))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := w.client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body struct {
		ID string `json:"id"`
	}
	if json.NewDecoder(resp.Body).Decode(&body) != nil || body.ID != "ctx" || !slices.Equal(paths(w.created()), []string{"/api/v1/contexts/ctx"}) {
		t.Errorf("the answer %q, created %v", body.ID, w.created())
	}
}

// The server refuses to delete a policy a stack is attached to, so what a
// scenario attached goes after the stacks and modules it was attached to,
// and every kind that keeps a space goes at all.
func TestUnitADeployedCleanupDeletesEveryKindASpaceIsKeptByAfterWhatUsesIt(t *testing.T) {
	api := &deployedAPI{kept: map[string][]string{}}
	d := deployedFixture(t, api)
	w := deployedWorld(t, d)
	if _, err := w.StartServer(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, k := range spacekinds.All {
		for _, c := range k.Collections {
			if _, err := w.API.Do(t.Context(), http.MethodPost, "/api/v1/"+c, map[string]string{"name": c}); err != nil {
				t.Fatal(err)
			}
			want = append(want, c+"/"+c)
		}
	}
	if err := d.end(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(slices.Values(api.deletes)); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
		t.Fatalf("deleted %v; want each of %v once", got, want)
	}
	for _, used := range []string{"policies/policies", "contexts/contexts", "worker-pools/worker-pools", "azure-integrations/azure-integrations"} {
		for _, user := range []string{"stacks/stacks", "modules/modules"} {
			if slices.Index(api.deletes, used) < slices.Index(api.deletes, user) {
				t.Errorf("deleted %s before %s: %v", used, user, api.deletes)
			}
		}
	}
}
