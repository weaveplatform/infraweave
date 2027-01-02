package entrafake_test

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/cloud/adapters/azure/entrafake"
)

func TestUnitOwnedApplicationsArePagedAndOnlyTheOwnersOwn(t *testing.T) {
	f := start(t)
	f.fake.AddSecret(tenant, "operator", "secret")
	_, tok := f.token(t, url.Values{
		"grant_type": {"client_credentials"}, "client_id": {"operator"}, "client_secret": {"secret"},
		"scope": {"https://graph/.default"},
	})
	token, _ := tok["access_token"].(string)
	want := make([]string, 0, 3)
	for _, name := range []string{"one", "two", "three"} {
		want = append(want, f.fake.AddOwned("operator", name).ID)
	}
	f.fake.AddOwned("another-operator", "theirs")

	path := "/v1.0/servicePrincipals(appId='operator')/ownedObjects/microsoft.graph.application"
	var got []string
	pages := 0
	for path != "" {
		status, body := f.do(t, http.MethodGet, path, token, "")
		if status != http.StatusOK {
			t.Fatalf("%s answered %d %v", path, status, body)
		}
		pages++
		values, _ := body["value"].([]any)
		if len(values) > entrafake.OwnedPage {
			t.Errorf("a page of %d", len(values))
		}
		for _, v := range values {
			a, _ := v.(map[string]any)
			if a["@odata.type"] != "#microsoft.graph.application" {
				t.Errorf("listed %v", a)
			}
			id, _ := a["id"].(string)
			got = append(got, id)
		}
		next, _ := body["@odata.nextLink"].(string)
		path = strings.TrimPrefix(next, f.srv.URL)
	}
	if !slices.Equal(got, want) || pages != 2 {
		t.Errorf("listed %v in %d pages, want %v in 2", got, pages, want)
	}

	for name, c := range map[string]struct {
		path, code string
		status     int
	}{
		"a principal by object ID": {"/v1.0/servicePrincipals/operator/ownedObjects/microsoft.graph.application", "", http.StatusNotFound},
		"an unclosed appId":        {"/v1.0/servicePrincipals(appId='operator/ownedObjects/microsoft.graph.application", "Request_BadRequest", http.StatusBadRequest},
		"another addressing":       {"/v1.0/users(appId='operator')/ownedObjects/microsoft.graph.application", "Request_BadRequest", http.StatusBadRequest},
		"a skiptoken of no page": {
			"/v1.0/servicePrincipals(appId='operator')/ownedObjects/microsoft.graph.application?$skiptoken=x",
			"Request_UnsupportedQuery", http.StatusBadRequest,
		},
	} {
		status, body := f.do(t, http.MethodGet, c.path, token, "")
		e, _ := body["error"].(map[string]any)
		if status != c.status || (c.code != "" && e["code"] != c.code) {
			t.Errorf("%s answered %d %v", name, status, body)
		}
	}
	if status, _ := f.do(t, http.MethodGet, "/v1.0/servicePrincipals(appId='operator')/ownedObjects/microsoft.graph.application",
		"", ""); status != http.StatusUnauthorized {
		t.Errorf("without a token %d", status)
	}
}
