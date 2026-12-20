package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/app/config"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/pkg/client/operator"
	"github.com/weaveplatform/infraweave/pkg/sdk"
)

// operatorModel is the operator API over organizations in memory, one
// account a page, recording each call it answers as "<method> <path>".
type operatorModel struct {
	mu    sync.Mutex
	orgs  []operator.Organization
	items map[string][][]operator.ContentItem
	// refuse answers a deletion of the item or the organization it names
	// with a problem, and deleted are what has been deleted.
	refuse  map[string]int
	deleted map[string]bool
	calls   []string
}

func newOperatorModel() *operatorModel {
	return &operatorModel{
		orgs: []operator.Organization{
			{Id: "01ORGACME", Slug: "acme", Name: "Acme"},
			{Id: "01ORGGLOBEX", Slug: "globex", Name: "Globex"},
		},
		items: map[string][][]operator.ContentItem{
			"acme": {
				{
					{Kind: operator.ContentItemKindStack, Id: "01STACKINFRA", Name: "Infra"},
					{Kind: operator.ContentItemKindAws, Id: "01AWSDEPLOY", Name: "Deploy"},
					{Kind: operator.ContentItemKindAzure, Id: "01AZUREPROD", Name: "Prod"},
					{Kind: operator.ContentItemKindGcp, Id: "01STACKINFRA", Name: "iw-01stackinfra@p.iam.gserviceaccount.com"},
				},
				{{Kind: operator.ContentItemKindStack, Id: "01STACKWEB", Name: "Web"}},
			},
			"globex": {{}},
		},
		refuse: map[string]int{}, deleted: map[string]bool{},
	}
}

func (m *operatorModel) problem(w http.ResponseWriter, status int, slug, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(sdk.Problem{Type: sdk.TypePrefix + slug, Title: slug, Status: status, Detail: detail})
}

func (m *operatorModel) json(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// handler serves the model on chi, as the operator API's routes are.
func (m *operatorModel) handler() http.Handler {
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			m.mu.Lock()
			m.calls = append(m.calls, r.Method+" "+r.URL.Path)
			m.mu.Unlock()
			next.ServeHTTP(w, r)
		})
	})
	r.Get("/organizations", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		var live []operator.Organization
		for _, o := range m.orgs {
			if !m.deleted["organization "+o.Slug] {
				live = append(live, o)
			}
		}
		page := operator.OrganizationPage{Items: live[:min(1, len(live))]}
		if r.URL.Query().Get("cursor") == "" && len(live) > 1 {
			page.NextCursor = new("second")
		} else if r.URL.Query().Get("cursor") != "" {
			page.Items = live[1:]
		}
		m.json(w, page)
	})
	r.Route("/organizations/{org}", func(r chi.Router) {
		r.Get("/", func(w http.ResponseWriter, r *http.Request) {
			m.mu.Lock()
			defer m.mu.Unlock()
			if m.deleted["organization "+chi.URLParam(r, "org")] {
				m.problem(w, http.StatusNotFound, "not-found", "No such organization.")
				return
			}
			m.json(w, operator.Organization{Slug: chi.URLParam(r, "org")})
		})
		r.Delete("/", func(w http.ResponseWriter, r *http.Request) {
			m.deleteOf(w, "organization "+chi.URLParam(r, "org"))
		})
		r.Get("/contents", func(w http.ResponseWriter, r *http.Request) {
			m.mu.Lock()
			defer m.mu.Unlock()
			accounts := m.items[chi.URLParam(r, "org")]
			at := 0
			if r.URL.Query().Get("cursor") != "" {
				at = 1
			}
			var a operator.AccountContents
			for _, i := range accounts[at] {
				if m.deleted[string(i.Kind)+" "+i.Id] || (i.Kind == operator.ContentItemKindGcp && m.deleted["stack "+i.Id]) {
					continue
				}
				if i.Kind == operator.ContentItemKindStack {
					a.Stacks = append(a.Stacks, i)
				} else {
					a.Integrations = append(a.Integrations, i)
				}
			}
			page := operator.OrganizationContentsPage{Items: []operator.AccountContents{a}}
			if at+1 < len(accounts) {
				page.NextCursor = new("next")
			}
			m.json(w, page)
		})
		r.Delete("/stacks/{stack}", func(w http.ResponseWriter, r *http.Request) {
			m.deleteOf(w, "stack "+chi.URLParam(r, "stack"))
		})
		r.Delete("/integrations/{kind}/{id}", func(w http.ResponseWriter, r *http.Request) {
			m.deleteOf(w, chi.URLParam(r, "kind")+" "+chi.URLParam(r, "id"))
		})
	})
	return r
}

// deleteOf answers the deletion of what: the refusal set for it, a 404
// once it is gone, and otherwise 204.
func (m *operatorModel) deleteOf(w http.ResponseWriter, what string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch status := m.refuse[what]; {
	case status != 0:
		m.problem(w, status, "service-unavailable", "Microsoft Graph failed to delete the Entra application.")
	case m.deleted[what], m.deleted["stack "+strings.TrimPrefix(what, "gcp ")]:
		m.problem(w, http.StatusNotFound, "not-found", "No such thing.")
	default:
		m.deleted[what] = true
		w.WriteHeader(http.StatusNoContent)
	}
}

// deletions are the model's DELETE calls, in order.
func (m *operatorModel) deletions() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, c := range m.calls {
		if strings.HasPrefix(c, "DELETE ") {
			out = append(out, strings.TrimPrefix(c, "DELETE /organizations/"))
		}
	}
	return out
}

// sweepModel is the cloud's principals in memory.
type sweepModel struct {
	held    []cloudapi.Principal
	listErr error
	delErr  map[string]error
}

func (s *sweepModel) List(context.Context) ([]cloudapi.Principal, error) {
	return slices.Clone(s.held), s.listErr
}

func (s *sweepModel) Delete(_ context.Context, p cloudapi.Principal) error {
	if err := s.delErr[p.ID]; err != nil {
		return err
	}
	s.held = slices.DeleteFunc(s.held, func(h cloudapi.Principal) bool { return h == p })
	return nil
}

// run runs uninstall against m and s, answering what it wrote.
func run(t *testing.T, m *operatorModel, s cloudapi.Principals, del bool) (string, error) {
	t.Helper()
	srv := httptest.NewServer(http.StripPrefix("/operator/v1", m.handler()))
	t.Cleanup(srv.Close)
	c, err := sdk.New(srv.URL, sdk.WithToken("operator-token"), sdk.WithRetry(sdk.NoRetry))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	err = uninstall(t.Context(), c.Operator, s, &out, del)
	return out.String(), err
}

func TestUnitUninstallListsWithoutDeleting(t *testing.T) {
	m := newOperatorModel()
	out, err := run(t, m, &sweepModel{}, false)
	if err != nil {
		t.Fatal(err)
	}
	want := "acme stack 01STACKINFRA Infra\nacme stack 01STACKWEB Web\nacme azure 01AZUREPROD Prod\n" +
		"acme gcp 01STACKINFRA iw-01stackinfra@p.iam.gserviceaccount.com\nacme aws 01AWSDEPLOY Deploy\n" +
		"acme organization 01ORGACME Acme\nglobex organization 01ORGGLOBEX Globex\n"
	if out != want {
		t.Errorf("wrote\n%s\nwant\n%s", out, want)
	}
	if d := m.deletions(); len(d) != 0 {
		t.Errorf("deleted %v", d)
	}
}

func TestUnitUninstallDeletesStacksThenIntegrationsThenTheOrganization(t *testing.T) {
	m := newOperatorModel()
	s := &sweepModel{held: []cloudapi.Principal{
		{Kind: cloudapi.PrincipalEntraApplication, ID: "object-left", Name: "infraweave-acme-01LEFT"},
		{Kind: cloudapi.PrincipalGCPServiceAccount, ID: "iw-left@p.iam.gserviceaccount.com", Name: "iw-left@p.iam.gserviceaccount.com"},
	}}
	out, err := run(t, m, s, true)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// Each deletion is sent twice: the second reads it back as a 404.
	want := []string{
		"acme/stacks/01STACKINFRA", "acme/stacks/01STACKINFRA", "acme/stacks/01STACKWEB", "acme/stacks/01STACKWEB",
		"acme/integrations/azure/01AZUREPROD", "acme/integrations/azure/01AZUREPROD", "acme/integrations/gcp/01STACKINFRA",
		"acme/integrations/aws/01AWSDEPLOY", "acme/integrations/aws/01AWSDEPLOY",
		"acme", "globex",
	}
	if got := m.deletions(); !slices.Equal(got, want) {
		t.Errorf("deleted\n%v\nwant\n%v", got, want)
	}
	for _, line := range []string{
		"deleted acme stack 01STACKINFRA Infra\n", "deleted acme organization 01ORGACME Acme\n",
		"deleted globex organization 01ORGGLOBEX Globex\n",
		"deleted installation entra-application object-left infraweave-acme-01LEFT\n",
		"deleted installation gcp-service-account iw-left@p.iam.gserviceaccount.com",
		uninstallNotes[0], uninstallNotes[1], uninstallNotes[2],
	} {
		if !strings.Contains(out, line) {
			t.Errorf("wrote no %q:\n%s", line, out)
		}
	}
	if !strings.Contains(out, "deleted acme gcp 01STACKINFRA ") {
		t.Errorf("read the stack's Google Cloud integration back as no deletion:\n%s", out)
	}
	if len(s.held) != 0 {
		t.Errorf("the sweep left %v", s.held)
	}
}

func TestUnitUninstallKeepsWhatTheAPIRefusesAndExitsNonZero(t *testing.T) {
	m := newOperatorModel()
	m.refuse["azure 01AZUREPROD"] = http.StatusServiceUnavailable
	s := &sweepModel{held: []cloudapi.Principal{{Kind: cloudapi.PrincipalEntraApplication, ID: "object-prod", Name: "infraweave-acme-01AZUREPROD"}}}
	out, err := run(t, m, s, true)
	if !errors.Is(err, ErrRemains) || !strings.Contains(err.Error(), "acme azure 01AZUREPROD Prod") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(out, "kept acme azure 01AZUREPROD Prod: the deletion answered 503 service-unavailable: Microsoft Graph failed") ||
		!strings.Contains(out, "kept acme organization 01ORGACME Acme") || !strings.Contains(out, "deleted globex organization") {
		t.Errorf("wrote\n%s", out)
	}
	if slices.Contains(m.deletions(), "acme") || len(s.held) != 1 {
		t.Errorf("deleted %v, the sweep left %v", m.deletions(), s.held)
	}

	delete(m.refuse, "azure 01AZUREPROD")
	if out, err := run(t, m, s, true); err != nil || !strings.Contains(out, "deleted acme organization") || len(s.held) != 0 {
		t.Errorf("the second run: %v\n%s", err, out)
	}
}

func TestUnitUninstallNamesWhatTheCloudKeeps(t *testing.T) {
	broken := errors.New("graph is down")
	s := &sweepModel{
		held:   []cloudapi.Principal{{Kind: cloudapi.PrincipalEntraApplication, ID: "object-left", Name: "left"}},
		delErr: map[string]error{"object-left": broken},
	}
	out, err := run(t, newOperatorModel(), s, true)
	if !errors.Is(err, ErrRemains) || !strings.Contains(out, "kept installation entra-application object-left left: graph is down") {
		t.Errorf("%v\n%s", err, out)
	}
	s.listErr = broken
	if _, err := run(t, newOperatorModel(), s, true); !errors.Is(err, ErrRemains) || !errors.Is(err, broken) {
		t.Errorf("a listing the cloud refuses = %v", err)
	}
}

func TestUnitUninstallStopsAtAListingTheAPIRefuses(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"type":"` + sdk.TypePrefix + `unauthenticated","title":"Unauthenticated","status":401,"detail":"The request carries no valid credential."}`))
	}))
	t.Cleanup(srv.Close)
	c, err := sdk.New(srv.URL, sdk.WithRetry(sdk.NoRetry))
	if err != nil {
		t.Fatal(err)
	}
	err = uninstall(t.Context(), c.Operator, &sweepModel{}, &strings.Builder{}, true)
	if !errors.Is(err, ErrUninstall) || !strings.Contains(err.Error(), "401 unauthenticated") {
		t.Errorf("err = %v", err)
	}

	if err := Uninstall(t.Context(), config.Config{}, OperatorKey{}, &strings.Builder{}, false); err == nil {
		t.Error("an uninstall without server.public_url ran")
	}
}

func TestUnitUninstallUnderThePlatformIdentitySkipsTheEntraSweepAndNamesIt(t *testing.T) {
	m := newOperatorModel()
	r := chi.NewRouter()
	r.Post(sdk.ExchangePath, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jwt":"operator-token","validUntil":4102444800}`))
	})
	r.Mount("/operator/v1", m.handler())
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	var c config.Config
	c.Server.PublicURL = srv.URL
	// No Graph answers here: a sweep that signed in would fail the run.
	c.Cloud.Azure.TenantID = "00000000-0000-0000-0000-000000000001"
	c.Cloud.Azure.ClientID = "00000000-0000-0000-0000-000000000002"
	c.Cloud.Azure.GraphEndpoint = "http://127.0.0.1:1"
	c.Cloud.Azure.Identity = "platform"
	var out strings.Builder
	if err := Uninstall(t.Context(), c, OperatorKey{ID: "01OPERATORKEY", Secret: "operator-secret"}, &out, true); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	var skipped []string
	for _, l := range lines {
		if strings.HasPrefix(l, "skipped ") {
			skipped = append(skipped, l)
		}
	}
	if len(skipped) != 1 || !strings.Contains(skipped[0], "Entra") ||
		!strings.Contains(skipped[0], "inside the cluster under the platform identity") {
		t.Errorf("named the skipped check as %q:\n%s", skipped, out.String())
	}
	for _, line := range []string{"deleted acme organization 01ORGACME Acme", "deleted globex organization 01ORGGLOBEX Globex", uninstallNotes[0]} {
		if !slices.Contains(lines, line) {
			t.Errorf("wrote no %q:\n%s", line, out.String())
		}
	}
}
