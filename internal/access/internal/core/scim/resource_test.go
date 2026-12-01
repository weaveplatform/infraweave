package scim_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/scim"
)

func TestUnitUserFromAttributes(t *testing.T) {
	u, err := scim.UserFromAttributes(map[string]any{
		"UserName": "ann", "externalId": "e-ann", "displayName": "Ann A",
		"name":   map[string]any{"GivenName": "Ann", "familyName": "A", "formatted": "Ann A."},
		"emails": []any{nil, map[string]any{"value": "a@x"}, map[string]any{"value": "p@x", "primary": true}, map[string]any{"value": "z@x"}},
		"active": "False", "phoneNumbers": []any{"ignored"}, "title": 7,
	})
	want := scim.User{
		UserName: "ann", ExternalID: "e-ann", DisplayName: "Ann A",
		Name: scim.Name{Given: "Ann", Family: "A", Formatted: "Ann A."}, Email: "p@x",
	}
	if err != nil || !reflect.DeepEqual(u, want) {
		t.Errorf("UserFromAttributes = %+v, %v", u, err)
	}
	if u.Attributes()["emails"] == nil || u.Attributes()["displayName"] != "Ann A" {
		t.Errorf("Attributes = %v", u.Attributes())
	}
	if a := (scim.User{UserName: "bo"}).Attributes(); a["emails"] != nil || a["displayName"] != nil || a["name"] != nil {
		t.Errorf("a bare user's Attributes = %v", a)
	}
	one, err := scim.UserFromAttributes(map[string]any{"userName": "cy", "emails": map[string]any{"value": "c@x"}})
	if err != nil || one.Email != "c@x" {
		t.Errorf("one e-mail object = %+v, %v", one, err)
	}
	for name, attrs := range map[string]map[string]any{
		"no userName":        {"displayName": "x"},
		"blank userName":     {"userName": " "},
		"numeric userName":   {"userName": 3},
		"active not boolean": {"userName": "a", "active": "maybe"},
		"name not object":    {"userName": "a", "name": "Ann"},
		"name part numeric":  {"userName": "a", "name": map[string]any{"givenName": 1}},
		"email not object":   {"userName": "a", "emails": []any{"a@x"}},
		"email numeric":      {"userName": "a", "emails": []any{map[string]any{"value": 1}}},
		"id":                 {"userName": "a", "id": "x"},
	} {
		if _, err := scim.UserFromAttributes(attrs); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if _, err := scim.UserFromAttributes(map[string]any{"userName": "a", "id": "x"}); !errors.Is(err, scim.ErrMutability) {
		t.Errorf("an id = %v", err)
	}
}

func TestUnitMemberName(t *testing.T) {
	for want, u := range map[string]scim.User{
		"Dee":      {UserName: "d", DisplayName: "Dee", Name: scim.Name{Formatted: "F"}},
		"F":        {UserName: "d", Name: scim.Name{Formatted: "F", Given: "G"}},
		"G Family": {UserName: "d", Name: scim.Name{Given: "G", Family: "Family"}},
		"d":        {UserName: "d"},
	} {
		if got := u.MemberName(); got != want {
			t.Errorf("MemberName of %+v = %q", u, got)
		}
	}
}

// TestUnitUserPatch checks a user PATCH in each shape an identity
// provider sends: a path, a dotted path-less key as Entra ID sends, an
// e-mail by value filter, and removal.
func TestUnitUserPatch(t *testing.T) {
	u := scim.User{UserName: "ann", Active: true, Email: "old@x", Name: scim.Name{Given: "Ann"}}
	got, err := u.Patch([]scim.Operation{
		{Op: scim.OpReplace, Path: scim.Path{Attr: "emails", Where: &scim.Filter{Attr: "type", Value: "work"}, Sub: "value"}, Value: "new@x"},
		{Op: scim.OpReplace, Path: scim.Path{Attr: "name", Sub: "familyName"}, Value: "A"},
		{Op: scim.OpAdd, Value: map[string]any{"name.givenName": "Annie", "displayName": "AA", "active": false}},
		{Op: scim.OpRemove, Path: scim.Path{Attr: "displayName"}},
		{Op: scim.OpReplace, Path: scim.Path{Attr: "urn:ext:2.0:User:department"}, Value: "x"},
		{Op: scim.OpReplace, Path: scim.Path{Attr: "name"}, Value: map[string]any{"givenName": "Ann", "familyName": "B"}},
	})
	want := scim.User{UserName: "ann", Email: "new@x", Name: scim.Name{Given: "Ann", Family: "B"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Patch = %+v, %v", got, err)
	}
	if got, err := u.Patch([]scim.Operation{{Op: scim.OpRemove, Path: scim.Path{Attr: "name"}}}); err != nil || got.Name != (scim.Name{}) {
		t.Errorf("remove name = %+v, %v", got, err)
	}
	if got, err := u.Patch([]scim.Operation{{
		Op: scim.OpReplace, Path: scim.Path{Attr: "emails"},
		Value: []any{map[string]any{"value": "list@x"}},
	}}); err != nil || got.Email != "list@x" {
		t.Errorf("replace emails = %+v, %v", got, err)
	}
	for name, op := range map[string]scim.Operation{
		"remove active":      {Op: scim.OpRemove, Path: scim.Path{Attr: "active"}},
		"an unknown op":      {Op: "move", Path: scim.Path{Attr: "title"}},
		"no path, no object": {Op: scim.OpReplace, Value: "x"},
		"a bad dotted value": {Op: scim.OpReplace, Value: map[string]any{"name.givenName": 1}},
	} {
		if _, err := u.Patch([]scim.Operation{op}); !errors.Is(err, scim.ErrInvalidValue) {
			t.Errorf("%s = %v", name, err)
		}
	}
	// Removing a required attribute is mutability, RFC 7644 § 3.5.2.2.
	if _, err := u.Patch([]scim.Operation{{Op: scim.OpRemove, Path: scim.Path{Attr: "userName"}}}); !errors.Is(err, scim.ErrMutability) {
		t.Errorf("remove userName = %v", err)
	}
}

func TestUnitGroupPatch(t *testing.T) {
	g, err := scim.GroupFromAttributes(map[string]any{
		"displayName": "ops", "externalId": "e-ops",
		"members": []any{map[string]any{"value": "u1", "display": "One"}, map[string]any{"value": "u2"}},
	})
	if err != nil || len(g.Members) != 2 || g.Members[0].Display != "One" {
		t.Fatalf("GroupFromAttributes = %+v, %v", g, err)
	}
	if a := g.Attributes(); a["displayName"] != "ops" || len(a["members"].([]any)) != 2 {
		t.Errorf("Attributes = %v", a)
	}
	got, err := g.Patch([]scim.Operation{
		{Op: scim.OpRemove, Path: scim.Path{Attr: "members", Where: &scim.Filter{Attr: "value", Value: "u1"}}},
		{Op: scim.OpAdd, Path: scim.Path{Attr: "members"}, Value: []any{map[string]any{"value": "u3"}, map[string]any{"value": "u2"}}},
		{Op: scim.OpRemove, Path: scim.Path{Attr: "members"}, Value: []any{map[string]any{"value": "u2"}}},
		{Op: scim.OpReplace, Value: map[string]any{"displayName": "dev"}},
		{Op: scim.OpRemove, Path: scim.Path{Attr: "externalId"}},
	})
	if err != nil || got.DisplayName != "dev" || got.ExternalID != "" ||
		!reflect.DeepEqual(got.Members, []scim.GroupMember{{Value: "u3"}}) {
		t.Errorf("Patch = %+v, %v", got, err)
	}
	if got, err := g.Patch([]scim.Operation{{
		Op: scim.OpReplace, Path: scim.Path{Attr: "members"},
		Value: map[string]any{"value": "u9"},
	}}); err != nil || !reflect.DeepEqual(got.Members, []scim.GroupMember{{Value: "u9"}}) {
		t.Errorf("replace members = %+v, %v", got, err)
	}
	if got, err := g.Patch([]scim.Operation{{Op: scim.OpRemove, Path: scim.Path{Attr: "members"}}}); err != nil || len(got.Members) != 0 {
		t.Errorf("remove every member = %+v, %v", got, err)
	}
	for name, c := range map[string]struct {
		op   scim.Operation
		want error
	}{
		"remove displayName":  {scim.Operation{Op: scim.OpRemove, Path: scim.Path{Attr: "displayName"}}, scim.ErrMutability},
		"members by display":  {scim.Operation{Op: scim.OpRemove, Path: scim.Path{Attr: "members", Where: &scim.Filter{Attr: "display", Value: "x"}}}, scim.ErrInvalidFilter},
		"a member without id": {scim.Operation{Op: scim.OpAdd, Path: scim.Path{Attr: "members"}, Value: []any{map[string]any{"display": "x"}}}, scim.ErrInvalidValue},
		"a member not object": {scim.Operation{Op: scim.OpAdd, Path: scim.Path{Attr: "members"}, Value: []any{"u1"}}, scim.ErrInvalidValue},
		"remove bad members":  {scim.Operation{Op: scim.OpRemove, Path: scim.Path{Attr: "members"}, Value: 3}, scim.ErrInvalidValue},
		"an unknown op":       {scim.Operation{Op: "move", Path: scim.Path{Attr: "members"}}, scim.ErrInvalidValue},
		"an unknown op on id": {scim.Operation{Op: "move", Path: scim.Path{Attr: "displayName"}}, scim.ErrInvalidValue},
		"no path, no object":  {scim.Operation{Op: scim.OpAdd, Value: "x"}, scim.ErrInvalidValue},
		"set the id":          {scim.Operation{Op: scim.OpReplace, Path: scim.Path{Attr: "id"}, Value: "x"}, scim.ErrMutability},
	} {
		if _, err := g.Patch([]scim.Operation{c.op}); !errors.Is(err, c.want) {
			t.Errorf("%s = %v", name, err)
		}
	}
}

// TestUnitNormalise checks Entra ID's shapes are read as standard SCIM:
// capitalised ops and string booleans, at the top, at the path active and
// inside a path-less value, and that anything else is left as it is.
func TestUnitNormalise(t *testing.T) {
	read := func(b []byte) map[string]any {
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	got := read(scim.Normalise([]byte(`{"schemas":["urn:ietf:params:scim:api:messages:2.0:PatchOp"],"Operations":[
		{"op":"Replace","path":"active","value":"False"},
		{"op":"Add","value":{"Active":"True","displayName":"x"}},
		{"op":"replace","path":"title","value":"True"},
		"not an op"]}`)))
	ops := got["Operations"].([]any)
	if o := ops[0].(map[string]any); o["op"] != "replace" || o["value"] != false {
		t.Errorf("op 0 = %v", o)
	}
	if o := ops[1].(map[string]any); o["op"] != "add" || o["value"].(map[string]any)["Active"] != true {
		t.Errorf("op 1 = %v", o)
	}
	if o := ops[2].(map[string]any); o["value"] != "True" {
		t.Errorf("a title's string = %v", o)
	}
	if got := read(scim.Normalise([]byte(`{"userName":"a","active":"true","n":1.5}`))); got["active"] != true || got["n"] != 1.5 {
		t.Errorf("a body's active = %v", got)
	}
	for _, body := range []string{`{"userName":"a","active":true}`, `not json`, `[1]`, `{"active":"maybe"}`} {
		if got := string(scim.Normalise([]byte(body))); got != body {
			t.Errorf("Normalise(%s) = %s", body, got)
		}
	}
}

func TestUnitFilterOf(t *testing.T) {
	f, err := scim.FilterOf("USERNAME", "a", scim.FilterUserName, scim.FilterID)
	if err != nil || f != (scim.Filter{Attr: scim.FilterUserName, Value: "a"}) {
		t.Errorf("FilterOf = %+v, %v", f, err)
	}
	if _, err := scim.FilterOf("title", "a", scim.FilterUserName); !errors.Is(err, scim.ErrInvalidFilter) {
		t.Errorf("an unfilterable attribute = %v", err)
	}
}
