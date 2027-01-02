package gcpfake_test

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/gcp/gcpfake"
)

func TestUnitIAMListsAProjectsAccountsAPageAtATime(t *testing.T) {
	f := gcpfake.New(gcpfake.Options{Project: project, Token: installation})
	f.AddProject("second-installation")
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	want := make([]string, 0, 3)
	for _, id := range []string{"iw-one-000000", "iw-two-000000", "iw-three-0000"} {
		want = append(want, f.AddCreated(project, id).Email)
	}
	slices.Sort(want)
	theirs := f.AddCreated("second-installation", "iw-theirs-000").Email

	base := srv.URL + "/v1/projects/" + project + "/serviceAccounts"
	got := make([]string, 0, 3)
	pages := 0
	for next := base + "?pageSize=100"; next != ""; {
		status, body := call(t, http.MethodGet, next, installation, "")
		if status != http.StatusOK {
			t.Fatalf("%s answered %d %v", next, status, body)
		}
		pages++
		accounts, _ := body["accounts"].([]any)
		if len(accounts) > gcpfake.ListPage {
			t.Errorf("a page of %d", len(accounts))
		}
		for _, a := range accounts {
			m, _ := a.(map[string]any)
			email, _ := m["email"].(string)
			got = append(got, email)
		}
		next = ""
		if tok, _ := body["nextPageToken"].(string); tok != "" {
			next = base + "?pageToken=" + tok
		}
	}
	if !slices.Equal(got, want) || pages != 2 {
		t.Errorf("listed %v in %d pages, want %v in 2", got, pages, want)
	}
	status, body := call(t, http.MethodGet, srv.URL+"/v1/projects/second-installation/serviceAccounts?pageSize=1", installation, "")
	if accounts, _ := body["accounts"].([]any); status != http.StatusOK || len(accounts) != 1 {
		t.Errorf("the further project answered %d %v, want %s", status, body, theirs)
	}
	for name, c := range map[string]struct {
		url, bearer string
		status      int
	}{
		"a page token of no page": {base + "?pageToken=x", installation, http.StatusBadRequest},
		"another project":         {srv.URL + "/v1/projects/elsewhere/serviceAccounts", installation, http.StatusForbidden},
		"another bearer":          {base, "ya29.someone-else", http.StatusUnauthorized},
	} {
		if status, body := call(t, http.MethodGet, c.url, c.bearer, ""); status != c.status {
			t.Errorf("%s answered %d %v", name, status, body)
		}
	}
}
