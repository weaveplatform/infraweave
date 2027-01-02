package http_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	vcshttp "github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/http"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/integration"
)

// ask sends one request to srv's operations and decodes its JSON answer.
func ask(ctx context.Context, t *testing.T, srv vcshttp.Server, method, path, body string) (int, map[string]any) {
	t.Helper()
	h := api.Handler(api.NewStrictHandlerWithOptions(conditionalServer{Server: srv}, nil,
		api.StrictHTTPServerOptions{ResponseErrorHandlerFunc: problem.ResponseError}))
	r := httptest.NewRequestWithContext(ctx, method, path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if method == http.MethodPatch {
		r.Header.Set("Content-Type", "application/merge-patch+json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s = %d %s: %v", method, path, w.Code, w.Body.String(), err)
	}
	return w.Code, out
}

func TestUnitProviderReadsNameTheULID(t *testing.T) {
	f := newFixture(t)
	for path, id := range map[string]string{
		"/gitlab-integrations/":               f.gitlab,
		"/bitbucket-datacenter-integrations/": f.dc,
		"/azure-dev-ops-repo-integrations/":   f.azure,
	} {
		if code, got := ask(f.ctx, t, f.srv, http.MethodGet, path+id, ""); code != http.StatusOK || got["ulid"] != id {
			t.Errorf("GET %s%s = %d, ulid %v", path, id, code, got["ulid"])
		}
	}
}

// writes is a transaction the fixture store ignores.
type writes struct{ pgx.Tx }

func (writes) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (writes) Commit(context.Context) error   { return nil }
func (writes) Rollback(context.Context) error { return nil }

type writesDB struct{}

func (writesDB) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return writes{}, nil }

func (s *store) Write(_ context.Context, in integration.Integration, _ *integration.Secrets) error {
	s.rows[in.ID] = in
	return nil
}

func TestUnitTriggerRunPerCommitUpdates(t *testing.T) {
	f := newGitHubFixture(t)
	f.srv = vcshttp.New(integration.New(integration.Deps{
		Store: f.store, DB: writesDB{}, Spaces: f.spaces, Authz: authz{top: f.spaces.top},
		Providers: []string{integration.GitHubEnterprise},
	}), f.spaces, nil, nil)
	path := "/github-enterprise-integrations/" + f.ghe
	const put = `{"apiHost":"https://ghe.example","webhookSecret":"hook","customInput":{"space":"acme"}`
	for _, tt := range []struct {
		name, method, body string
		want               bool
	}{
		{"an update turns it on", http.MethodPut, put + `,"triggerRunPerCommit":true}`, true},
		{"an update that omits it keeps it", http.MethodPut, put + `}`, true},
		{"a patch of another member keeps it", http.MethodPatch, `{"customInput":{"description":"ours"}}`, true},
		{"a patch turns it off", http.MethodPatch, `{"triggerRunPerCommit":false}`, false},
		{"a patch turns it on", http.MethodPatch, `{"triggerRunPerCommit":true}`, true},
		{"a patch that removes it resets it", http.MethodPatch, `{"triggerRunPerCommit":null}`, false},
	} {
		code, got := ask(f.ctx, t, f.srv, tt.method, path, tt.body)
		if code != http.StatusOK || got["triggerRunPerCommit"] != tt.want {
			t.Errorf("%s = %d %v, want %t", tt.name, code, got, tt.want)
		}
		if _, read := ask(f.ctx, t, f.srv, http.MethodGet, path, ""); read["triggerRunPerCommit"] != tt.want {
			t.Errorf("%s, read back = %v, want %t", tt.name, read["triggerRunPerCommit"], tt.want)
		}
	}
	id, _ := kernel.ParseULID(f.ghe)
	if in := f.store.rows[id]; in.Settings.AppID != "7" {
		t.Errorf("an update lost the App: %+v", in.Settings)
	}
}
