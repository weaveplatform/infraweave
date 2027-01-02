package entrafake

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// OwnedPage is how many applications each page of a service principal's
// owned applications holds, small so a client's paging is exercised.
const OwnedPage = 2

// owned answers GET /v1.0/servicePrincipals(appId='<id>')/ownedObjects/
// microsoft.graph.application: the applications the client id created,
// oldest first, OwnedPage at a time, each page but the last with an
// absolute @odata.nextLink carrying $skiptoken. A principal addressed any
// other way answers 400 Request_BadRequest, and a $skiptoken the fake did
// not give 400 Request_UnsupportedQuery.
func (f *Fake) owned(w http.ResponseWriter, r *http.Request) {
	c := Call{Method: r.Method, Path: r.URL.Path}
	defer func() { f.record(c) }()
	if ok, _ := f.graph(w, r, &c); !ok {
		return
	}
	lit, ok := strings.CutPrefix(chi.URLParam(r, "principal"), "servicePrincipals(appId='")
	appID, closed := strings.CutSuffix(lit, "')")
	if !ok || !closed || appID == "" || strings.Contains(appID, "'") {
		c.Status = graphError(w, http.StatusBadRequest, "Request_BadRequest",
			"Invalid object identifier '"+chi.URLParam(r, "principal")+"'.")
		return
	}
	from := 0
	if skip := r.URL.Query().Get("$skiptoken"); skip != "" {
		n, err := strconv.Atoi(skip)
		if err != nil || n < 0 {
			c.Status = graphError(w, http.StatusBadRequest, "Request_UnsupportedQuery", "The $skiptoken is invalid.")
			return
		}
		from = n
	}
	var mine []map[string]any
	for _, a := range f.Applications() {
		if a.Owner == appID {
			mine = append(mine, map[string]any{
				"@odata.type": "#microsoft.graph.application", "id": a.ID, "appId": a.AppID, "displayName": a.DisplayName,
			})
		}
	}
	from = min(from, len(mine))
	to := min(from+OwnedPage, len(mine))
	body := map[string]any{"value": append([]map[string]any{}, mine[from:to]...)}
	if to < len(mine) {
		q := r.URL.Query()
		q.Set("$skiptoken", strconv.Itoa(to))
		body["@odata.nextLink"] = base(r) + r.URL.EscapedPath() + "?" + strings.ReplaceAll(q.Encode(), "+", "%20")
	}
	c.Status = http.StatusOK
	writeJSON(w, http.StatusOK, body)
}

// AddOwned makes the client owner own one more application named
// displayName, as one created by an earlier call that failed after Graph
// wrote it, and answers it.
func (f *Fake) AddOwned(owner, displayName string) Application {
	f.mu.Lock()
	defer f.mu.Unlock()
	app := &Application{
		ID: uuid.NewString(), AppID: uuid.NewString(), DisplayName: displayName, SignInAudience: "AzureADMultipleOrgs",
		RequiredResourceAccess: []RequiredResourceAccess{}, CreatedDateTime: time.Now().UTC(), Owner: owner,
	}
	f.addApplication(app)
	return *app
}
