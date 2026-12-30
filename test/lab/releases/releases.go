package releases

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/test/deps"
)

// Serve answers the vendors section that reads the indexes, which end with
// the test. Each index has its vendor's own form.
func Serve(tb testing.TB) map[string]any {
	tb.Helper()
	r := chi.NewRouter()
	for path, body := range map[string]string{
		"/terraform":  fmt.Sprintf(`[{"version":%q,"timestamp_created":"2026-01-01T00:00:00Z"}]`, deps.Terraform.Version),
		"/opentofu":   fmt.Sprintf(`{"versions":[{"id":%q}]}`, deps.OpenTofu.Version),
		"/terragrunt": `[{"tag_name":"v1.0.0","published_at":"2026-01-01T00:00:00Z"}]`,
	} {
		r.Get(path, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(body)) })
	}
	srv := httptest.NewServer(r)
	tb.Cleanup(srv.Close)
	return map[string]any{
		"terraform_index": srv.URL + "/terraform", "opentofu_index": srv.URL + "/opentofu", "terragrunt_index": srv.URL + "/terragrunt",
	}
}
