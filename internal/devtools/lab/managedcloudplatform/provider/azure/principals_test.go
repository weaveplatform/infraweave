package azure_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/azure"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const (
	// operatorPrincipal is the object ID of the operator application's
	// service principal.
	operatorPrincipal = "0a1b2c3d-4e5f-4a6b-8c7d-9e0f1a2b3c4d"
	// otherPrincipal is another application's service principal.
	otherPrincipal = "5f4e3d2c-1b0a-4987-a6b5-c4d3e2f1a0b9"
	graphToken     = "graph-token-7c41"
)

// sweepNow is the clock of every sweep, and sweepCutoff the cutoff a
// twelve-hour age bound gives it.
var (
	sweepNow    = time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	sweepCutoff = sweepNow.Add(-12 * time.Hour)
)

func withOperator() provider.Identifiers {
	out := maps.Clone(ids)
	out[azure.OperatorPrincipalKey] = operatorPrincipal
	return out
}

// app is one Entra application of the Graph model.
type app struct {
	id, name string
	created  time.Time
	owners   []map[string]string
}

// spOwner is a service principal owner as Graph lists it to a caller that
// may read applications but not service principals: its type and object ID
// alone.
func spOwner(id string) map[string]string {
	return map[string]string{"@odata.type": "#microsoft.graph.servicePrincipal", "id": id}
}

// graphModel models Microsoft Graph's applications collection: listing in
// pages of pageSize, reading one application and its owners, and deleting
// one, which a read still sees for lingering more reads, as Graph's
// replication does.
type graphModel struct {
	t         *testing.T
	pageSize  int
	lingering int

	mu       sync.Mutex
	apps     map[string]app
	order    []string
	deleted  []string
	reads    map[string]int
	requests []string
	// fail answers the requests whose method and path it names with the
	// status.
	fail map[string]int
}

func newGraph(t *testing.T, apps ...app) (*graphModel, *httptest.Server) {
	t.Helper()
	g := &graphModel{t: t, pageSize: 2, apps: map[string]app{}, reads: map[string]int{}, fail: map[string]int{}}
	for _, a := range apps {
		g.apps[a.id] = a
		g.order = append(g.order, a.id)
	}
	r := chi.NewRouter()
	var server *httptest.Server
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			g.mu.Lock()
			g.requests = append(g.requests, req.Method+" "+req.URL.Path)
			status, failing := g.fail[req.Method+" "+req.URL.Path]
			g.mu.Unlock()
			if req.Header.Get("Authorization") != "Bearer "+graphToken {
				writeGraphError(w, http.StatusUnauthorized, "InvalidAuthenticationToken")
				return
			}
			if failing {
				writeGraphError(w, status, "Authorization_RequestDenied")
				return
			}
			next.ServeHTTP(w, req)
		})
	})
	r.Get("/v1.0/applications", func(w http.ResponseWriter, req *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if req.URL.Query().Get("$select") != "id,displayName,createdDateTime" {
			writeGraphError(w, http.StatusBadRequest, "BadRequest")
			return
		}
		skip, _ := strconv.Atoi(req.URL.Query().Get("$skiptoken"))
		var live []string
		for _, id := range g.order {
			if _, ok := g.apps[id]; ok {
				live = append(live, id)
			}
		}
		end := min(skip+g.pageSize, len(live))
		page := map[string]any{"value": g.values(live[skip:end])}
		if end < len(live) {
			page["@odata.nextLink"] = server.URL + "/v1.0/applications?$select=id,displayName,createdDateTime&$skiptoken=" + strconv.Itoa(end)
		}
		writeJSON(w, http.StatusOK, page)
	})
	r.Get("/v1.0/applications/{id}", func(w http.ResponseWriter, req *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		id := chi.URLParam(req, "id")
		a, ok := g.apps[id]
		if !ok && slices.Contains(g.deleted, id) && g.reads[id] < g.lingering {
			g.reads[id]++
			writeJSON(w, http.StatusOK, map[string]any{"id": id})
			return
		}
		if !ok {
			writeGraphError(w, http.StatusNotFound, "Request_ResourceNotFound")
			return
		}
		writeJSON(w, http.StatusOK, g.values([]string{a.id})[0])
	})
	r.Get("/v1.0/applications/{id}/owners", func(w http.ResponseWriter, req *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if req.URL.Query().Get("$select") != "id" {
			writeGraphError(w, http.StatusBadRequest, "BadRequest")
			return
		}
		a, ok := g.apps[chi.URLParam(req, "id")]
		if !ok {
			writeGraphError(w, http.StatusNotFound, "Request_ResourceNotFound")
			return
		}
		owners := a.owners
		if owners == nil {
			owners = []map[string]string{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"value": owners})
	})
	r.Delete("/v1.0/applications/{id}", func(w http.ResponseWriter, req *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		id := chi.URLParam(req, "id")
		if _, ok := g.apps[id]; !ok {
			writeGraphError(w, http.StatusNotFound, "Request_ResourceNotFound")
			return
		}
		delete(g.apps, id)
		g.deleted = append(g.deleted, id)
		w.WriteHeader(http.StatusNoContent)
	})
	server = httptest.NewServer(r)
	t.Cleanup(server.Close)
	return g, server
}

func (g *graphModel) values(order []string) []map[string]any {
	out := make([]map[string]any, 0, len(order))
	for _, id := range order {
		a := g.apps[id]
		v := map[string]any{"id": a.id, "displayName": a.name}
		if !a.created.IsZero() {
			v["createdDateTime"] = a.created.Format(time.RFC3339)
		}
		out = append(out, v)
	}
	return out
}

func (g *graphModel) deletes() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	return slices.Clone(g.deleted)
}

func (g *graphModel) deleteRequests() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	n := 0
	for _, r := range g.requests {
		if strings.HasPrefix(r, http.MethodDelete+" ") {
			n++
		}
	}
	return n
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeGraphError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": "the request names " + graphToken}})
}

// sweeper is the azure provider calling the Graph model, signed in through
// an az that answers the Graph token.
func sweeper(t *testing.T, server *httptest.Server, rules ...providertest.Rule) (*azure.Provider, *providertest.Recorded) {
	t.Helper()
	rules = append(rules, rule("az", 0, `{"accessToken":"`+graphToken+`","expiresOn":"2026-12-17 13:00:00"}`, "", "account get-access-token --resource-type ms-graph"))
	p, rec := reaper(t, rules...)
	p.Graph = server.URL + "/v1.0"
	p.Client = server.Client()
	return p, rec
}

const (
	integrationID = "a0000000-0000-4000-8000-000000000001"
	foreignID     = "a0000000-0000-4000-8000-000000000002"
	unprefixedID  = "a0000000-0000-4000-8000-000000000003"
	recentID      = "a0000000-0000-4000-8000-000000000004"
	undatedID     = "a0000000-0000-4000-8000-000000000005"
	ownerlessID   = "a0000000-0000-4000-8000-000000000006"
)

// tenantApps are a tenant's applications: one integration's application a
// dead run left, and one each that a single condition of the filter keeps.
func tenantApps() []app {
	old := sweepCutoff.Add(-time.Hour)
	operator := []map[string]string{spOwner(operatorPrincipal)}
	return []app{
		{id: integrationID, name: azure.IntegrationPrefix + "acct-01KCQ0S5W3J8M9N2P4R6T8V0X2", created: old, owners: operator},
		{
			id: foreignID, name: azure.IntegrationPrefix + "acct-01KCQ0S5W3J8M9N2P4R6T8V0X3", created: old,
			owners: []map[string]string{spOwner(otherPrincipal), {"@odata.type": "#microsoft.graph.user", "id": operatorPrincipal}},
		},
		{id: unprefixedID, name: "infraweave operator", created: old, owners: operator},
		{id: recentID, name: azure.IntegrationPrefix + "acct-01KCQ0S5W3J8M9N2P4R6T8V0X4", created: sweepCutoff.Add(time.Minute), owners: operator},
		{id: undatedID, name: azure.IntegrationPrefix + "acct-01KCQ0S5W3J8M9N2P4R6T8V0X5", owners: operator},
		{id: ownerlessID, name: azure.IntegrationPrefix + "acct-01KCQ0S5W3J8M9N2P4R6T8V0X6", created: old},
	}
}

func TestUnitTheReaperDeletesOnlyApplicationsTheOperatorOwns(t *testing.T) {
	g, server := newGraph(t, tenantApps()...)
	g.lingering = 2
	p, _ := sweeper(t, server)
	listed, err := p.Principals(t.Context(), withOperator(), sweepCutoff)
	if err != nil {
		t.Fatal(err)
	}
	keep := map[string]string{}
	for _, pr := range listed {
		if pr.Kind != azure.ApplicationKind {
			t.Errorf("%s is listed as %s", pr.ID, pr.Kind)
		}
		keep[pr.ID] = pr.Keep
	}
	want := map[string]string{
		integrationID: "", foreignID: provider.KeepOwner, unprefixedID: provider.KeepName,
		recentID: provider.KeepRecent, undatedID: provider.KeepUndated, ownerlessID: provider.KeepOwner,
	}
	if !maps.Equal(keep, want) {
		t.Fatalf("the filter decides %v, want %v", keep, want)
	}
	for _, pr := range listed {
		if pr.Keep != "" {
			continue
		}
		if pr.Name != azure.IntegrationPrefix+"acct-01KCQ0S5W3J8M9N2P4R6T8V0X2" || !pr.CreatedAt.Equal(sweepCutoff.Add(-time.Hour)) || pr.Deletion != azure.SoftDeleted {
			t.Errorf("the admitted application is %+v", pr)
		}
		if err := p.DeletePrincipal(t.Context(), withOperator(), pr, sweepCutoff); err != nil {
			t.Fatalf("DeletePrincipal = %v", err)
		}
	}
	if got := g.deletes(); !slices.Equal(got, []string{integrationID}) {
		t.Errorf("Graph deleted %v, want only the operator's integration application", got)
	}
	// The delete is soft: the sweep never asks deleted items to purge it.
	g.mu.Lock()
	for _, r := range g.requests {
		if strings.Contains(r, "deletedItems") {
			t.Errorf("the sweep called %s", r)
		}
	}
	g.mu.Unlock()
	// The readback asks until Graph answers 404, past the reads that still
	// see the deleted application.
	g.mu.Lock()
	reads := g.reads[integrationID]
	g.mu.Unlock()
	if reads != 2 {
		t.Errorf("the readback read the deleted application %d times before its 404, want 2", reads)
	}
	again, err := p.Principals(t.Context(), withOperator(), sweepCutoff)
	if err != nil || slices.ContainsFunc(again, func(pr provider.Principal) bool { return pr.ID == integrationID }) {
		t.Errorf("a second listing = %+v, %v; want the application gone", again, err)
	}
}

func TestUnitARecentOrForeignApplicationIsKept(t *testing.T) {
	g, server := newGraph(t, tenantApps()...)
	p, _ := sweeper(t, server)
	// Asked to delete what the filter keeps, as a listing that has since
	// gone stale would, the provider reads it again and refuses.
	for _, a := range tenantApps()[1:] {
		pr := provider.Principal{Kind: azure.ApplicationKind, ID: a.id, Name: a.name, CreatedAt: a.created}
		if err := p.DeletePrincipal(t.Context(), withOperator(), pr, sweepCutoff); !errors.Is(err, azure.ErrRefused) {
			t.Errorf("DeletePrincipal(%s) = %v, want ErrRefused", a.name, err)
		}
	}
	if n := g.deleteRequests(); n != 0 {
		t.Errorf("%d DELETE requests reached Graph", n)
	}
	t.Run("an application whose owner changed after the listing", func(t *testing.T) {
		g, server := newGraph(t, tenantApps()[0])
		p, _ := sweeper(t, server)
		listed, err := p.Principals(t.Context(), withOperator(), sweepCutoff)
		if err != nil || len(listed) != 1 || listed[0].Keep != "" {
			t.Fatalf("Principals = %+v, %v", listed, err)
		}
		g.mu.Lock()
		a := g.apps[integrationID]
		a.owners = []map[string]string{spOwner(otherPrincipal)}
		g.apps[integrationID] = a
		g.mu.Unlock()
		if err := p.DeletePrincipal(t.Context(), withOperator(), listed[0], sweepCutoff); !errors.Is(err, azure.ErrRefused) || g.deleteRequests() != 0 {
			t.Errorf("DeletePrincipal = %v after %d DELETE requests, want ErrRefused and none", err, g.deleteRequests())
		}
	})
	t.Run("an application created after a later cutoff", func(t *testing.T) {
		g, server := newGraph(t, tenantApps()[0])
		p, _ := sweeper(t, server)
		pr := provider.Principal{Kind: azure.ApplicationKind, ID: integrationID}
		if err := p.DeletePrincipal(t.Context(), withOperator(), pr, sweepCutoff.Add(-2*time.Hour)); !errors.Is(err, azure.ErrRefused) || g.deleteRequests() != 0 {
			t.Errorf("DeletePrincipal = %v, want ErrRefused and no DELETE", err)
		}
	})
}

func TestUnitTheApplicationSweepRefusesWhatItCannotRead(t *testing.T) {
	t.Run("identifiers without the operator application", func(t *testing.T) {
		_, server := newGraph(t)
		p, rec := sweeper(t, server)
		if _, err := p.Principals(t.Context(), ids, sweepCutoff); !errors.Is(err, provider.ErrIdentifiers) {
			t.Errorf("Principals = %v, want ErrIdentifiers", err)
		}
		pr := provider.Principal{Kind: azure.ApplicationKind, ID: integrationID}
		if err := p.DeletePrincipal(t.Context(), ids, pr, sweepCutoff); !errors.Is(err, provider.ErrIdentifiers) {
			t.Errorf("DeletePrincipal = %v, want ErrIdentifiers", err)
		}
		if _, err := p.Principals(t.Context(), provider.Identifiers{}, sweepCutoff); !errors.Is(err, provider.ErrIdentifiers) {
			t.Errorf("Principals without identifiers = %v, want ErrIdentifiers", err)
		}
		if len(rec.Commands()) != 0 {
			t.Errorf("commands ran: %q", rec.Commands())
		}
	})
	t.Run("a principal that is no application's object ID", func(t *testing.T) {
		_, server := newGraph(t)
		p, rec := sweeper(t, server)
		for _, pr := range []provider.Principal{
			{Kind: "integration-service-account", ID: integrationID},
			{Kind: azure.ApplicationKind, ID: "../servicePrincipals/" + integrationID},
			{Kind: azure.ApplicationKind, ID: strings.ToUpper(integrationID)},
		} {
			if err := p.DeletePrincipal(t.Context(), withOperator(), pr, sweepCutoff); !errors.Is(err, azure.ErrRefused) {
				t.Errorf("DeletePrincipal(%+v) = %v, want ErrRefused", pr, err)
			}
		}
		if len(rec.Commands()) != 0 {
			t.Errorf("commands ran: %q", rec.Commands())
		}
	})
	t.Run("no Graph token", func(t *testing.T) {
		_, server := newGraph(t)
		for _, answer := range []providertest.Rule{
			rule("az", 1, "", "AADSTS700024", "account get-access-token"),
			rule("az", 0, `{"accessToken":""}`, "", "account get-access-token"),
		} {
			p, _ := reaper(t, answer)
			p.Graph, p.Client = server.URL+"/v1.0", server.Client()
			if _, err := p.Principals(t.Context(), withOperator(), sweepCutoff); !errors.Is(err, provider.ErrUnavailable) {
				t.Errorf("Principals = %v, want ErrUnavailable", err)
			}
			if err := p.DeletePrincipal(
				t.Context(),
				withOperator(),
				provider.Principal{Kind: azure.ApplicationKind, ID: integrationID},
				sweepCutoff,
			); !errors.Is(
				err,
				provider.ErrUnavailable,
			) {
				t.Errorf("DeletePrincipal = %v, want ErrUnavailable", err)
			}
		}
	})
	for name, failing := range map[string]string{
		"the listing is refused":              "GET /v1.0/applications",
		"an application's owners are refused": "GET /v1.0/applications/" + integrationID + "/owners",
	} {
		t.Run(name, func(t *testing.T) {
			g, server := newGraph(t, tenantApps()...)
			g.fail[failing] = http.StatusForbidden
			p, _ := sweeper(t, server)
			listed, err := p.Principals(t.Context(), withOperator(), sweepCutoff)
			if !errors.Is(err, provider.ErrUnavailable) || listed != nil {
				t.Errorf("Principals = %+v, %v; want nil and ErrUnavailable", listed, err)
			}
			if err != nil && (!strings.Contains(err.Error(), "403 Authorization_RequestDenied") || strings.Contains(err.Error(), graphToken)) {
				t.Errorf("the error %q names no status and code, or names the token", err)
			}
		})
	}
	for name, failing := range map[string]string{
		"the read is refused":    "GET /v1.0/applications/" + integrationID,
		"the owners are refused": "GET /v1.0/applications/" + integrationID + "/owners",
		"the delete is refused":  "DELETE /v1.0/applications/" + integrationID,
	} {
		t.Run(name, func(t *testing.T) {
			g, server := newGraph(t, tenantApps()...)
			g.fail[failing] = http.StatusForbidden
			p, _ := sweeper(t, server)
			err := p.DeletePrincipal(t.Context(), withOperator(), provider.Principal{Kind: azure.ApplicationKind, ID: integrationID}, sweepCutoff)
			if !errors.Is(err, provider.ErrUnavailable) || len(g.deletes()) != 0 {
				t.Errorf("DeletePrincipal = %v after deleting %v, want ErrUnavailable and nothing deleted", err, g.deletes())
			}
		})
	}
}

func TestUnitAnApplicationAlreadyGoneIsDeleted(t *testing.T) {
	g, server := newGraph(t)
	p, _ := sweeper(t, server)
	if err := p.DeletePrincipal(t.Context(), withOperator(), provider.Principal{Kind: azure.ApplicationKind, ID: integrationID}, sweepCutoff); err != nil {
		t.Errorf("DeletePrincipal of an absent application = %v", err)
	}
	if n := g.deleteRequests(); n != 0 {
		t.Errorf("%d DELETE requests reached Graph", n)
	}
}

func TestUnitTheReadbackEndsWithItsBound(t *testing.T) {
	g, server := newGraph(t, tenantApps()[0])
	g.lingering = 1 << 30
	p, _ := sweeper(t, server)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	err := p.DeletePrincipal(ctx, withOperator(), provider.Principal{Kind: azure.ApplicationKind, ID: integrationID}, sweepCutoff)
	if err == nil || len(g.deletes()) != 1 {
		t.Errorf("DeletePrincipal = %v after deleting %v, want the bound's error after the delete", err, g.deletes())
	}
}

func TestUnitTheSweepFollowsOnlyLinksOnGraphsEndpoint(t *testing.T) {
	r := chi.NewRouter()
	r.Get("/v1.0/applications", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"value": []any{}, "@odata.nextLink": "https://elsewhere.example/v1.0/applications?$skiptoken=1"})
	})
	server := httptest.NewServer(r)
	t.Cleanup(server.Close)
	p, _ := sweeper(t, server)
	if _, err := p.Principals(t.Context(), withOperator(), sweepCutoff); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Principals = %v, want ErrUnavailable", err)
	}
	r2 := chi.NewRouter()
	r2.Get("/v1.0/applications", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{not json")) })
	malformed := httptest.NewServer(r2)
	t.Cleanup(malformed.Close)
	p, _ = sweeper(t, malformed)
	if _, err := p.Principals(t.Context(), withOperator(), sweepCutoff); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("Principals of malformed JSON = %v, want ErrUnavailable", err)
	}
	closed := httptest.NewServer(r)
	closed.Close()
	p, _ = sweeper(t, closed)
	if _, err := p.Principals(t.Context(), withOperator(), sweepCutoff); !errors.Is(err, provider.ErrUnavailable) || strings.Contains(err.Error(), graphToken) {
		t.Errorf("Principals of an unreachable Graph = %v, want ErrUnavailable", err)
	}
}

func TestUnitTheSweepCallsGraphByDefault(t *testing.T) {
	p := &azure.Provider{}
	if p.Graph != "" || azure.GraphURL != "https://graph.microsoft.com/v1.0" {
		t.Errorf("the default endpoint is %q", azure.GraphURL)
	}
	if err := provider.CheckIdentifiers(p.IdentifierKeys(), withOperator()); err != nil {
		t.Errorf("CheckIdentifiers with the operator application = %v", err)
	}
	bad := withOperator()
	bad[azure.OperatorPrincipalKey] = "not-a-guid"
	if err := provider.CheckIdentifiers(p.IdentifierKeys(), bad); err == nil {
		t.Error("CheckIdentifiers accepts an operator application that is no client ID")
	}
}

// The prefix is the product's own: integration.DisplayName names every
// integration's application with it.
func TestUnitTheIntegrationPrefixIsTheProducts(t *testing.T) {
	raw, err := repofiles.Read(t, "internal/cloud/core/integration/azure.go")
	if err != nil {
		t.Fatal(err)
	}
	if want := `return "` + azure.IntegrationPrefix + `" + account + "-" + id.String()`; !strings.Contains(string(raw), want) {
		t.Errorf("integration.DisplayName no longer returns %s", want)
	}
}
