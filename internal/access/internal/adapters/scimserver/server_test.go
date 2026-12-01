package scimserver_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/access/internal/adapters/scimserver"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/authn"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/port"
	core "github.com/weaveplatform/infraweave/internal/access/internal/core/scim"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/token"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

const base = "https://iw.example/scim/v2"

// provisioner keeps users and groups in memory as core.Provisioner
// would, with fail answered by every call when it is set.
type provisioner struct {
	scope  error
	fail   error
	users  []core.User
	groups []core.Group
	seen   []core.Filter
	ops    []core.Operation
}

func (p *provisioner) Scope(_ context.Context, pr kernel.Principal) (core.Scope, error) {
	if pr.Kind != kernel.PrincipalSCIM {
		return core.Scope{}, core.ErrUnauthenticated
	}
	return core.Scope{}, p.scope
}

func (p *provisioner) CreateUser(_ context.Context, _ core.Scope, attrs map[string]any) (core.User, error) {
	if p.fail != nil {
		return core.User{}, p.fail
	}
	u, err := core.UserFromAttributes(attrs)
	if err != nil {
		return core.User{}, err
	}
	for _, o := range p.users {
		if strings.EqualFold(o.UserName, u.UserName) {
			return core.User{}, core.ErrUniqueness
		}
	}
	u.ID, u.ProvisionedAt, u.UpdatedAt = kernel.NewULID(), time.Now(), time.Now()
	p.users = append(p.users, u)
	return u, nil
}

func (p *provisioner) find(id string) (int, error) {
	for i, u := range p.users {
		if u.ID.String() == id {
			return i, nil
		}
	}
	return 0, port.ErrNotFound
}

func (p *provisioner) User(_ context.Context, _ core.Scope, id string) (core.User, error) {
	i, err := p.find(id)
	if err != nil {
		return core.User{}, err
	}
	return p.users[i], nil
}

func (p *provisioner) Users(_ context.Context, _ core.Scope, f *core.Filter, start, count int) ([]core.User, int, error) {
	if p.fail != nil {
		return nil, 0, p.fail
	}
	var out []core.User
	for _, u := range p.users {
		if f != nil {
			p.seen = append(p.seen, *f)
			if (f.Attr == core.FilterUserName && !strings.EqualFold(u.UserName, f.Value)) ||
				(f.Attr == core.FilterExternalID && u.ExternalID != f.Value) ||
				(f.Attr == core.FilterDisplayName && u.DisplayName != f.Value) {
				continue
			}
		}
		out = append(out, u)
	}
	from := min(max(start, 1)-1, len(out))
	return out[from:min(from+count, len(out))], len(out), nil
}

func (p *provisioner) ReplaceUser(_ context.Context, _ core.Scope, id string, attrs map[string]any) (core.User, error) {
	i, err := p.find(id)
	if err != nil {
		return core.User{}, err
	}
	u, err := core.UserFromAttributes(attrs)
	if err != nil {
		return core.User{}, err
	}
	u.ID = p.users[i].ID
	p.users[i] = u
	return u, nil
}

func (p *provisioner) PatchUser(_ context.Context, _ core.Scope, id string, ops []core.Operation) (core.User, error) {
	if p.fail != nil {
		return core.User{}, p.fail
	}
	i, err := p.find(id)
	if err != nil {
		return core.User{}, err
	}
	p.ops = append(p.ops, ops...)
	u, err := p.users[i].Patch(ops)
	if err != nil {
		return core.User{}, err
	}
	p.users[i] = u
	return u, nil
}

func (p *provisioner) DeleteUser(_ context.Context, _ core.Scope, id string) error {
	i, err := p.find(id)
	if err != nil {
		return err
	}
	p.users = append(p.users[:i], p.users[i+1:]...)
	return nil
}

func (p *provisioner) CreateGroup(_ context.Context, _ core.Scope, attrs map[string]any) (core.Group, error) {
	g, err := core.GroupFromAttributes(attrs)
	if err != nil {
		return core.Group{}, err
	}
	g.ID = kernel.NewULID()
	p.groups = append(p.groups, g)
	return g, nil
}

func (p *provisioner) group(id string) (int, error) {
	for i, g := range p.groups {
		if g.ID.String() == id {
			return i, nil
		}
	}
	return 0, port.ErrNotFound
}

func (p *provisioner) Group(_ context.Context, _ core.Scope, id string) (core.Group, error) {
	i, err := p.group(id)
	if err != nil {
		return core.Group{}, err
	}
	return p.groups[i], nil
}

func (p *provisioner) Groups(_ context.Context, _ core.Scope, f *core.Filter, start, count int) ([]core.Group, int, error) {
	if p.fail != nil {
		return nil, 0, p.fail
	}
	var out []core.Group
	for _, g := range p.groups {
		if f != nil {
			p.seen = append(p.seen, *f)
			if f.Attr == core.FilterDisplayName && g.DisplayName != f.Value {
				continue
			}
		}
		out = append(out, g)
	}
	from := min(max(start, 1)-1, len(out))
	return out[from:min(from+count, len(out))], len(out), nil
}

func (p *provisioner) ReplaceGroup(_ context.Context, _ core.Scope, id string, attrs map[string]any) (core.Group, error) {
	i, err := p.group(id)
	if err != nil {
		return core.Group{}, err
	}
	g, err := core.GroupFromAttributes(attrs)
	if err != nil {
		return core.Group{}, err
	}
	g.ID = p.groups[i].ID
	p.groups[i] = g
	return g, nil
}

func (p *provisioner) PatchGroup(_ context.Context, _ core.Scope, id string, ops []core.Operation) (core.Group, error) {
	if p.fail != nil {
		return core.Group{}, p.fail
	}
	i, err := p.group(id)
	if err != nil {
		return core.Group{}, err
	}
	p.ops = append(p.ops, ops...)
	g, err := p.groups[i].Patch(ops)
	if err != nil {
		return core.Group{}, err
	}
	p.groups[i] = g
	return g, nil
}

func (p *provisioner) DeleteGroup(_ context.Context, _ core.Scope, id string) error {
	i, err := p.group(id)
	if err != nil {
		return err
	}
	p.groups = append(p.groups[:i], p.groups[i+1:]...)
	return nil
}

// server is the service provider over p behind an authenticator that
// admits the token "good" as a SCIM client.
func server(t *testing.T, p *provisioner) http.Handler {
	t.Helper()
	h, err := scimserver.New(p, base, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	auth := scimserver.NewAuthenticator(func(_ context.Context, raw string) (kernel.Principal, token.Claims, error) {
		switch raw {
		case "good":
			return kernel.Principal{Kind: kernel.PrincipalSCIM, ActorID: kernel.NewULID()}, token.Claims{}, nil
		case "member":
			return kernel.Principal{Kind: kernel.PrincipalUser}, token.Claims{}, nil
		case "down":
			return kernel.Principal{}, token.Claims{}, kernel.ErrUnavailable
		case "broken":
			return kernel.Principal{}, token.Claims{}, errors.New("broken")
		}
		return kernel.Principal{}, token.Claims{}, authn.ErrUnauthenticated
	})
	return auth.Middleware(nil)(h)
}

type answer struct {
	code int
	ct   string
	body map[string]any
}

func call(t *testing.T, h http.Handler, method, path, body string, header ...string) answer {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), method, "/scim/v2"+path, strings.NewReader(body))
	if body == "" {
		req.Body = http.NoBody
	}
	req.Header.Set("Authorization", "Bearer good")
	req.Header.Set("Content-Type", "application/scim+json")
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	out := answer{code: rec.Code, ct: rec.Header().Get("Content-Type")}
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out.body); err != nil {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
	}
	return out
}

func want(t *testing.T, a answer, code int, scimType string) {
	t.Helper()
	if a.code != code || a.ct != "application/scim+json" {
		t.Fatalf("answer %d %q %v, want %d", a.code, a.ct, a.body, code)
	}
	if code >= 400 {
		if got, _ := a.body["scimType"].(string); got != scimType {
			t.Errorf("scimType %q, want %q: %v", got, scimType, a.body)
		}
		if s, _ := a.body["schemas"].([]any); len(s) != 1 || s[0] != "urn:ietf:params:scim:api:messages:2.0:Error" {
			t.Errorf("error schemas %v", a.body)
		}
	}
}

func filter(f string) string { return url.QueryEscape(f) }

// TestUnitEntraSequence drives the requests Entra ID's provisioning
// sends: a lookup by userName, a POST, PATCHes with capitalised ops,
// string booleans, an e-mail by value filter and a path-less value map,
// the group lifecycle with members, and a deletion.
func TestUnitEntraSequence(t *testing.T) {
	p := &provisioner{}
	h := server(t, p)
	list := call(t, h, http.MethodGet, "/Users?filter="+filter(`userName eq "Test_User_1"`), "")
	want(t, list, http.StatusOK, "")
	if list.body["totalResults"] != 0.0 {
		t.Errorf("lookup = %v", list.body)
	}
	created := call(t, h, http.MethodPost, "/Users", `{
		"schemas":["urn:ietf:params:scim:schemas:core:2.0:User","urn:ietf:params:scim:schemas:extension:enterprise:2.0:User"],
		"externalId":"0a21f0f2","userName":"Test_User_1","active":"True",
		"emails":[{"primary":true,"type":"work","value":"t1@example.com"}],
		"meta":{"resourceType":"User"},
		"name":{"formatted":"givenName familyName","familyName":"familyName","givenName":"givenName"},
		"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User":{"department":"ops"},
		"roles":[]}`)
	want(t, created, http.StatusCreated, "")
	id, _ := created.body["id"].(string)
	if created.body["externalId"] != "0a21f0f2" || created.body["active"] != true || id == "" ||
		!strings.HasPrefix(created.body["meta"].(map[string]any)["location"].(string), base+"/Users/") {
		t.Fatalf("created = %v", created.body)
	}
	want(t, call(t, h, http.MethodGet, "/Users/"+id, ""), http.StatusOK, "")
	patched := call(t, h, http.MethodPatch, "/Users/"+id, `{
		"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],
		"Operations":[
			{"op":"Replace","path":"emails[type eq \"work\"].value","value":"new@example.com"},
			{"op":"Replace","path":"name.familyName","value":"updated"},
			{"op":"Replace","path":"active","value":"False"},
			{"op":"Add","path":"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User:department","value":"dev"}]}`)
	want(t, patched, http.StatusOK, "")
	u := p.users[0]
	if u.Email != "new@example.com" || u.Name.Family != "updated" || u.Active {
		t.Errorf("patched = %+v", u)
	}
	pathless := call(t, h, http.MethodPatch, "/Users/"+id, `{
		"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],
		"Operations":[{"op":"Replace","value":{"active":"True","displayName":"Shown","name.givenName":"Dotted"}}]}`)
	want(t, pathless, http.StatusOK, "")
	if u := p.users[0]; !u.Active || u.DisplayName != "Shown" || u.Name.Given != "Dotted" {
		t.Errorf("path-less = %+v", u)
	}

	group := call(t, h, http.MethodPost, "/Groups", `{
		"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],
		"externalId":"8aa1a0c0","displayName":"Group1","members":[]}`)
	want(t, group, http.StatusCreated, "")
	gid, _ := group.body["id"].(string)
	byName := call(t, h, http.MethodGet, "/Groups?excludedAttributes=members&filter="+filter(`displayName eq "Group1"`), "")
	want(t, byName, http.StatusOK, "")
	if byName.body["totalResults"] != 1.0 {
		t.Errorf("group lookup = %v", byName.body)
	}
	members := call(t, h, http.MethodPatch, "/Groups/"+gid, `{
		"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],
		"Operations":[
			{"op":"Replace","path":"displayName","value":"Group1-renamed"},
			{"op":"Add","path":"members","value":[{"$ref":null,"value":"`+id+`"}]}]}`)
	want(t, members, http.StatusOK, "")
	if g := p.groups[0]; g.DisplayName != "Group1-renamed" || len(g.Members) != 1 || g.Members[0].Value != id {
		t.Errorf("group = %+v", g)
	}
	removed := call(t, h, http.MethodPatch, "/Groups/"+gid, `{
		"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],
		"Operations":[{"op":"Remove","path":"members","value":[{"$ref":null,"value":"`+id+`"}]}]}`)
	want(t, removed, http.StatusOK, "")
	if g := p.groups[0]; len(g.Members) != 0 {
		t.Errorf("group after removal = %+v", g)
	}
	want(t, call(t, h, http.MethodDelete, "/Users/"+id, ""), http.StatusNoContent, "")
	want(t, call(t, h, http.MethodGet, "/Users/"+id, ""), http.StatusNotFound, "")
	want(t, call(t, h, http.MethodDelete, "/Groups/"+gid, ""), http.StatusNoContent, "")
}

// TestUnitOktaSequence drives Okta's: a lookup with paging, a POST, a
// PUT, a path-less PATCH deactivating, and group membership by value
// filter.
func TestUnitOktaSequence(t *testing.T) {
	p := &provisioner{}
	h := server(t, p)
	want(t, call(t, h, http.MethodGet, "/Users?filter="+filter(`userName eq "test.user@okta.local"`)+"&startIndex=1&count=100", ""), http.StatusOK, "")
	user := `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"test.user@okta.local",
		"name":{"givenName":"Test","familyName":"User"},
		"emails":[{"primary":true,"value":"test.user@okta.local","type":"work"}],
		"displayName":"Test User","locale":"en-US","externalId":"00ujl29u0le5T6Aj10h7","groups":[],
		"password":"1mz050nq","active":true}`
	created := call(t, h, http.MethodPost, "/Users", user)
	want(t, created, http.StatusCreated, "")
	want(t, call(t, h, http.MethodPost, "/Users", user), http.StatusConflict, "uniqueness")
	id := created.body["id"].(string)
	found := call(t, h, http.MethodGet, "/Users?filter="+filter(`userName eq "test.user@okta.local"`)+"&startIndex=1&count=100", "")
	if found.body["totalResults"] != 1.0 || len(found.body["Resources"].([]any)) != 1 {
		t.Errorf("found = %v", found.body)
	}
	put := call(t, h, http.MethodPut, "/Users/"+id, strings.Replace(user, `"Test User"`, `"Tester"`, 1))
	want(t, put, http.StatusOK, "")
	if p.users[0].DisplayName != "Tester" {
		t.Errorf("PUT = %+v", p.users[0])
	}
	want(t, call(t, h, http.MethodPatch, "/Users/"+id, `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],
		"Operations":[{"op":"replace","value":{"active":false}}]}`), http.StatusOK, "")
	if p.users[0].Active {
		t.Errorf("deactivated = %+v", p.users[0])
	}
	other := call(t, h, http.MethodPost, "/Users", strings.Replace(user, "test.user@", "other@", 1))
	oid := other.body["id"].(string)
	group := call(t, h, http.MethodPost, "/Groups", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],
		"displayName":"Test SCIMv2","members":[{"value":"`+id+`","display":"test.user@okta.local"}]}`)
	want(t, group, http.StatusCreated, "")
	gid := group.body["id"].(string)
	want(t, call(t, h, http.MethodGet, "/Groups/"+gid, ""), http.StatusOK, "")
	want(t, call(t, h, http.MethodPatch, "/Groups/"+gid, `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],
		"Operations":[
			{"op":"remove","path":"members[value eq \"`+id+`\"]"},
			{"op":"add","path":"members","value":[{"value":"`+oid+`","display":"other"}]}]}`), http.StatusOK, "")
	if g := p.groups[0]; len(g.Members) != 1 || g.Members[0].Value != oid {
		t.Errorf("group = %+v", g)
	}
	want(t, call(t, h, http.MethodPut, "/Groups/"+gid, `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],
		"displayName":"Renamed","members":[]}`), http.StatusOK, "")
	byMember := call(t, h, http.MethodGet, "/Groups?filter="+filter(`members[value eq "`+oid+`"]`), "")
	want(t, byMember, http.StatusOK, "")
	if last := p.seen[len(p.seen)-1]; last != (core.Filter{Attr: core.FilterMember, Value: oid}) {
		t.Errorf("member filter = %+v", last)
	}
}

// TestUnitDiscovery checks the discovery endpoints and the root queries.
func TestUnitDiscovery(t *testing.T) {
	p := &provisioner{}
	h := server(t, p)
	spc := call(t, h, http.MethodGet, "/ServiceProviderConfig", "")
	want(t, spc, http.StatusOK, "")
	for _, k := range []string{"bulk", "sort", "etag"} {
		if s, _ := spc.body[k].(map[string]any); s["supported"] != false {
			t.Errorf("%s = %v", k, spc.body[k])
		}
	}
	for _, k := range []string{"patch", "filter"} {
		if s, _ := spc.body[k].(map[string]any); s["supported"] != true {
			t.Errorf("%s = %v", k, spc.body[k])
		}
	}
	schemes := spc.body["authenticationSchemes"].([]any)
	if scheme := schemes[0].(map[string]any); scheme["type"] != "oauthbearertoken" {
		t.Errorf("schemes = %v", schemes)
	}
	// An unset documentationUri is absent: "" is no URI.
	if _, ok := spc.body["documentationUri"]; ok {
		t.Errorf("documentationUri = %q", spc.body["documentationUri"])
	}
	if _, ok := schemes[0].(map[string]any)["documentationUri"]; ok {
		t.Errorf("the scheme's documentationUri = %q", schemes[0].(map[string]any)["documentationUri"])
	}
	want(t, call(t, h, http.MethodGet, "/Schemas", ""), http.StatusOK, "")
	want(t, call(t, h, http.MethodGet, "/ResourceTypes", ""), http.StatusOK, "")
	call(t, h, http.MethodPost, "/Users", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"a"}`)
	call(t, h, http.MethodPost, "/Users", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"b"}`)
	call(t, h, http.MethodPost, "/Groups", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],"displayName":"g"}`)
	search := `{"schemas":["urn:ietf:params:scim:api:messages:2.0:SearchRequest"],"startIndex":2,"count":2}`
	root := call(t, h, http.MethodPost, "/.search", search)
	want(t, root, http.StatusOK, "")
	rs := root.body["Resources"].([]any)
	if root.body["totalResults"] != 3.0 || len(rs) != 2 ||
		rs[1].(map[string]any)["meta"].(map[string]any)["resourceType"] != "Group" {
		t.Errorf("root search = %v", root.body)
	}
	if got := call(t, h, http.MethodGet, "/?filter="+filter(`displayName eq "g"`), ""); got.body["totalResults"] != 1.0 {
		t.Errorf("root filter = %v", got.body)
	}
	if got := call(t, h, http.MethodGet, "/?filter="+filter(`userName eq "a"`), ""); got.body["totalResults"] != 1.0 {
		t.Errorf("root user filter = %v", got.body)
	}
	want(t, call(t, h, http.MethodGet, "/?filter="+filter(`title eq "a"`), ""), http.StatusBadRequest, "invalidFilter")
	users := call(t, h, http.MethodPost, "/Users/.search",
		`{"schemas":["urn:ietf:params:scim:api:messages:2.0:SearchRequest"],"filter":"userName eq \"b\""}`)
	want(t, users, http.StatusOK, "")
	if users.body["totalResults"] != 1.0 {
		t.Errorf("user search = %v", users.body)
	}
	want(t, call(t, h, http.MethodPost, "/Groups/.search",
		`{"schemas":["urn:ietf:params:scim:api:messages:2.0:SearchRequest"]}`), http.StatusOK, "")
}

// TestUnitRefusals checks every refusal is a SCIM error: credentials,
// the tier, media, filters other than eq on the filterable attributes,
// bodies, and the provisioner's errors.
func TestUnitRefusals(t *testing.T) {
	p := &provisioner{}
	h := server(t, p)
	for token, code := range map[string]int{
		"": http.StatusUnauthorized, "bad": http.StatusUnauthorized, "member": http.StatusUnauthorized,
		"down": http.StatusServiceUnavailable, "broken": http.StatusInternalServerError,
	} {
		header := []string{"Authorization", "Bearer " + token}
		if token == "" {
			header = []string{"Authorization", "Basic x"}
		}
		a := call(t, h, http.MethodGet, "/Users", "", header...)
		want(t, a, code, "")
	}
	for _, ct := range []string{"text/plain", "application/x-www-form-urlencoded", "not a type"} {
		want(t, call(t, h, http.MethodPost, "/Users", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"a"}`, "Content-Type", ct),
			http.StatusUnsupportedMediaType, "")
	}
	want(
		t,
		call(t, h, http.MethodPost, "/Users", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"json"}`, "Content-Type", "application/json; charset=utf-8"),
		http.StatusCreated,
		"",
	)
	for _, f := range []string{
		`title eq "a"`, `userName sw "a"`, `emails.value eq "a@x"`, `userName eq "a" or userName eq "b"`,
		`name.givenName eq "a"`, `active eq true`, `not valid`,
	} {
		want(t, call(t, h, http.MethodGet, "/Users?filter="+filter(f), ""), http.StatusBadRequest, "invalidFilter")
	}
	for _, f := range []string{`members eq "a"`, `members[display eq "a"]`, `members[value sw "a"]`, `userName eq "a"`} {
		want(t, call(t, h, http.MethodGet, "/Groups?filter="+filter(f), ""), http.StatusBadRequest, "invalidFilter")
	}
	want(t, call(t, h, http.MethodPost, "/Users", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"displayName":"no userName"}`), http.StatusBadRequest, "invalidValue")
	created := call(t, h, http.MethodPost, "/Users", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],"userName":"x"}`)
	id := created.body["id"].(string)
	want(t, call(t, h, http.MethodPatch, "/Users/"+id, `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],
		"Operations":[{"op":"replace","path":"emails[type sw \"w\"].value","value":"a@x"}]}`), http.StatusBadRequest, "invalidFilter")
	want(t, call(t, h, http.MethodPatch, "/Users/"+id, `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],
		"Operations":[{"op":"remove","path":"active"}]}`), http.StatusBadRequest, "invalidValue")
	want(t, call(t, h, http.MethodGet, "/Users/"+kernel.NewULID().String(), ""), http.StatusNotFound, "")

	for err, code := range map[error]int{
		core.ErrConflict:   http.StatusConflict,
		core.ErrMutability: http.StatusBadRequest,
		core.ErrUniqueness: http.StatusConflict,
		errors.New("boom"): http.StatusInternalServerError,
	} {
		p.fail = err
		want(t, call(t, h, http.MethodPatch, "/Users/"+id, `{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],
			"Operations":[{"op":"replace","path":"displayName","value":"a"}]}`), code, map[error]string{
			core.ErrMutability: "mutability", core.ErrUniqueness: "uniqueness",
		}[err])
	}
	p.fail = errors.New("boom")
	want(t, call(t, h, http.MethodGet, "/Users", ""), http.StatusInternalServerError, "")
	want(t, call(t, h, http.MethodGet, "/Groups", ""), http.StatusInternalServerError, "")
	want(t, call(t, h, http.MethodPost, "/.search", `{"schemas":["urn:ietf:params:scim:api:messages:2.0:SearchRequest"]}`),
		http.StatusInternalServerError, "")
	p.fail = nil

	for err, code := range map[error]int{
		core.ErrForbidden:  http.StatusForbidden,
		errors.New("down"): http.StatusInternalServerError,
	} {
		p.scope = err
		want(t, call(t, h, http.MethodGet, "/Users", ""), code, "")
	}
	p.scope = nil

	big := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/scim/v2/Users", strings.NewReader(`{"userName":"toolong"}`))
	big.Header.Set("Authorization", "Bearer good")
	rec := httptest.NewRecorder()
	big.Body = http.MaxBytesReader(rec, big.Body, 4)
	h.ServeHTTP(rec, big)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("a body past the bound = %d", rec.Code)
	}
	broken := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/scim/v2/Users", errReader{})
	broken.Header.Set("Authorization", "Bearer good")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, broken)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("an unreadable body = %d", rec.Code)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("reset") }

// TestUnitDiscoveryMethods checks the discovery endpoints are read with
// GET alone, refusing any other method with 405 as a SCIM error.
func TestUnitDiscoveryMethods(t *testing.T) {
	h := server(t, &provisioner{})
	for _, c := range []struct{ method, path string }{
		{http.MethodPost, "/ServiceProviderConfig"},
		{http.MethodPut, "/Schemas"},
		{http.MethodDelete, "/Schemas/urn:ietf:params:scim:schemas:core:2.0:User"},
		{http.MethodPatch, "/ResourceTypes/User"},
	} {
		want(t, call(t, h, c.method, c.path, ""), http.StatusMethodNotAllowed, "")
	}
	want(t, call(t, h, http.MethodGet, "/ResourceTypes/User", ""), http.StatusOK, "")
}

// TestUnitProjection checks attributes and excludedAttributes narrow the
// resources of every answer, in the query and in a search's body, by
// attribute, sub-attribute and schema URI, always keeping id and
// schemas, and that naming both is invalidSyntax.
func TestUnitProjection(t *testing.T) {
	p := &provisioner{}
	h := server(t, p)
	u := call(t, h, http.MethodPost, "/Users", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:User"],
		"userName":"kim","externalId":"e-kim","displayName":"Kim",
		"name":{"givenName":"Kim","familyName":"Lee","formatted":"Kim Lee"},
		"emails":[{"value":"kim@x","primary":true}]}`)
	want(t, u, http.StatusCreated, "")
	id := u.body["id"].(string)
	call(t, h, http.MethodPost, "/Groups", `{"schemas":["urn:ietf:params:scim:schemas:core:2.0:Group"],
		"displayName":"ops","members":[{"value":"`+id+`"}]}`)
	keys := func(m map[string]any) string {
		out := slices.Sorted(maps.Keys(m))
		return strings.Join(out, ",")
	}
	first := func(a answer) map[string]any {
		t.Helper()
		rs, _ := a.body["Resources"].([]any)
		if len(rs) == 0 {
			t.Fatalf("no resources: %v", a.body)
		}
		return rs[0].(map[string]any)
	}

	got := call(t, h, http.MethodGet, "/Users/"+id+"?attributes=userName", "")
	if want := "id,schemas,userName"; keys(got.body) != want {
		t.Errorf("attributes=userName: %v", got.body)
	}
	got = call(t, h, http.MethodGet, "/Users/"+id+"?attributes="+
		url.QueryEscape("urn:ietf:params:scim:schemas:core:2.0:User:name.givenName,NAME.familyName,userName.x,nickName,"+
			"urn:ietf:params:scim:schemas:extension:enterprise:2.0:User:costCenter"), "")
	if name, _ := got.body["name"].(map[string]any); keys(got.body) != "id,name,schemas" || keys(name) != "familyName,givenName" {
		t.Errorf("attributes by sub-attribute: %v", got.body)
	}
	got = call(t, h, http.MethodGet, "/Users?attributes=emails.value,emails.primary,emails.display", "")
	if e := first(got)["emails"].([]any)[0].(map[string]any); keys(e) != "primary,value" {
		t.Errorf("attributes of a multi-valued attribute: %v", e)
	}
	got = call(t, h, http.MethodGet, "/Users?excludedAttributes="+
		url.QueryEscape("emails.type,name.formatted,id,meta,userName.x,nickName"), "")
	res := first(got)
	if res["id"] != id || res["meta"] != nil || keys(res["name"].(map[string]any)) != "familyName,givenName" ||
		keys(res["emails"].([]any)[0].(map[string]any)) != "primary,value" || res["userName"] != "kim" {
		t.Errorf("excludedAttributes: %v", res)
	}
	got = call(t, h, http.MethodPost, "/.search",
		`{"schemas":["urn:ietf:params:scim:api:messages:2.0:SearchRequest"],"attributes":["displayName"]}`)
	if r := first(got); keys(r) != "displayName,id,schemas" {
		t.Errorf("a root search's attributes: %v", r)
	}
	got = call(t, h, http.MethodPost, "/Groups/.search",
		`{"schemas":["urn:ietf:params:scim:api:messages:2.0:SearchRequest"],"excludedAttributes":["members"]}`)
	if r := first(got); r["members"] != nil || r["displayName"] != "ops" {
		t.Errorf("a search's excludedAttributes: %v", r)
	}
	want(t, call(t, h, http.MethodGet, "/Users?attributes=userName&excludedAttributes=name", ""),
		http.StatusBadRequest, "invalidSyntax")
	want(t, call(t, h, http.MethodGet, "/Users/"+kernel.NewULID().String()+"?attributes=userName", ""),
		http.StatusNotFound, "")
}
