package apiusage_test

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/go-cmp/cmp"

	"github.com/weaveplatform/infraweave/internal/devtools/apiusage"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const (
	genFile     = "internal/platform/gen/api/server.gen.go"
	stubFile    = "internal/platform/gen/api/unimplemented.gen.go"
	appFile     = "internal/app/router.go"
	handlerFile = "internal/widgets/http.go"
)

const gen = `package api

import (
	"encoding/json"
	"example.com/outside/runtime"
)

type Color string

const (
	Red  Color = "RED"
	Blue Color = "BLUE"
)

type WidgetKind string

const WidgetKindWidget WidgetKind = "Widget"

type Widget struct {
	Kind    WidgetKind         ` + "`json:\"kind\"`" + `
	Name    string             ` + "`json:\"name\"`" + `
	Color   Color              ` + "`json:\"color\"`" + `
	Parts   []Part             ` + "`json:\"parts\"`" + `
	Note    *string            ` + "`json:\"note,omitempty\"`" + `
	Owner   *Owner             ` + "`json:\"owner,omitempty\"`" + `
	Shape   Shape              ` + "`json:\"shape\"`" + `
	Extra   map[string]Extra   ` + "`json:\"extra\"`" + `
	Next    *Widget            ` + "`json:\"next,omitempty\"`" + `
	Hidden  string             ` + "`json:\"-\"`" + `
}

type Part struct {
	Size  int32 ` + "`json:\"size\"`" + `
	Spare bool  ` + "`json:\"spare\"`" + `
}

type Owner struct {
	Email string ` + "`json:\"email\"`" + `
}

type Extra struct {
	Value string ` + "`json:\"value\"`" + `
}

type Shape struct{ union json.RawMessage }

func (t *Shape) FromRound(v Round) error { return nil }

type Round struct {
	Radius int32 ` + "`json:\"radius\"`" + `
	Exact  bool  ` + "`json:\"exact\"`" + `
}

type Settings struct {
	Limit int32 ` + "`json:\"limit\"`" + `
}

type WidgetGet200JSONResponse struct {
	Body Widget
}

type WidgetSettings200JSONResponse Settings

type WidgetGet404JSONResponse struct {
	Reason string ` + "`json:\"reason\"`" + `
}

type WidgetDelete200JSONResponse struct {
	Gone bool ` + "`json:\"gone\"`" + `
}

type WidgetGetResponseObject interface{ Visit(runtime.Writer) }
`

const stub = `package api

type UnimplementedStrict struct{}

func (UnimplementedStrict) WidgetGet() (WidgetGetResponseObject, error) {
	return nil, &problem.NotImplementedError{OperationID: "widget", Route: "GET /widget"}
}

func (UnimplementedStrict) WidgetSettings() error {
	return &problem.NotImplementedError{OperationID: "widgetSettings", Route: "GET /widget-settings"}
}

func (UnimplementedStrict) WidgetDelete() error {
	return &problem.NotImplementedError{OperationID: "widgetDelete", Route: "DELETE /widget"}
}

type other struct{}

func (other) Unrelated() {}
`

const app = `package app

import (
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/widgets"
)

type apiServer struct {
	widgets.Server
	unimplemented
}

type unimplemented struct{ api.UnimplementedStrict }
`

// handler gives every field a value but those each test case is about.
const handler = `package widgets

import (
	"example.com/outside/list"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
)

type Server struct{}

type model struct{ Limit int32 }

func size() int32 { return 1 }

func (Server) WidgetGet() (any, error) {
	name := "n"
	round := api.Round{Radius: size(), Exact: name == ""}
	w := api.Widget{
		Kind: api.WidgetKindWidget, Name: name, Color: api.Color(name), Parts: parts(),
		Note: &name, Owner: &api.Owner{Email: name}, Extra: map[string]api.Extra{"a": {name}},
	}
	w.Next = &w
	_ = w.Shape.FromRound(round)
	return api.WidgetGet200JSONResponse{Body: w}, nil
}

func parts() []api.Part {
	p := api.Part{Size: size()}
	p.Spare = true
	return []api.Part{p}
}

func (Server) WidgetSettings() error {
	m := model{Limit: size()}
	_ = api.WidgetSettings200JSONResponse(m)
	return nil
}
`

func tree(edit map[string]string) fstest.MapFS {
	files := map[string]string{
		genFile: gen, stubFile: stub, appFile: app, handlerFile: handler,
		"internal/app/router_test.go":   "package app\n\nnot Go",
		"internal/app/router_darwin.go": "package app\n\ntype apiServer struct{}\n",
		"internal/app/README.md":        "",
	}
	for k, v := range edit {
		files[k] = v
	}
	out := fstest.MapFS{}
	for k, v := range files {
		out[k] = &fstest.MapFile{Data: []byte(v)}
	}
	return out
}

func read(t *testing.T, files fstest.MapFS) *apiusage.Usage {
	t.Helper()
	u, err := apiusage.Read(files)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestUnitHandled(t *testing.T) {
	want := map[string]bool{"widget": true, "widgetSettings": true, "widgetDelete": false}
	if d := cmp.Diff(want, read(t, tree(nil)).Handled); d != "" {
		t.Errorf("handled (-want +got):\n%s", d)
	}
	removed := strings.Replace(handler, "func (Server) WidgetSettings()", "func WidgetSettings()", 1)
	if read(t, tree(map[string]string{handlerFile: removed})).Handled["widgetSettings"] {
		t.Error("an operation whose method is gone is still handled")
	}
}

func TestUnitUnset(t *testing.T) {
	if got := read(t, tree(nil)).Unset; len(got) != 0 {
		t.Fatalf("a product that sets every field has %+v unset", got)
	}
	for _, tc := range []struct {
		name string
		edit []string // old and new, in pairs
		want map[string]string
	}{
		{"never assigned", []string{"Name: name, ", ""}, map[string]string{"Widget.name": ""}},
		{"always nil", []string{"Note: &name", "Note: nil"}, map[string]string{"Widget.note": "nil"}},
		{"always empty", []string{"Parts: parts()", "Parts: []api.Part{}"}, map[string]string{"Widget.parts": "[]"}},
		{"always the empty struct", []string{"Owner: &api.Owner{Email: name}", "Owner: (&api.Owner{})"}, map[string]string{"Widget.owner": "{}", "Owner.email": ""}},
		{"always one enum value", []string{"Color: api.Color(name)", "Color: api.Red"}, map[string]string{"Widget.color": `"RED"`}},
		{"a converted constant", []string{"Color: api.Color(name)", `Color: api.Color("RED")`}, map[string]string{"Widget.color": `"RED"`}},
		{"one value in two places", []string{"Color: api.Color(name)", "Color: api.Red", "w.Next = &w", "w.Next = &api.Widget{Color: api.Red}"}, map[string]string{"Widget.color": `"RED"`}},
		{"two constants", []string{"Color: api.Color(name)", "Color: api.Red", "w.Next = &w", "w.Next = &api.Widget{Color: api.Blue}"}, nil},
		{"a constant some other literal leaves out", []string{"Color: api.Color(name)", "Color: api.Red", "w.Next = &w", "w.Next = &api.Widget{Name: name}"}, nil},
		{"a constant beside an error's empty literal", []string{
			"Color: api.Color(name)", "Color: api.Red",
			"func parts()", "func failed() (api.Widget, error) { return api.Widget{}, nil }\n\nfunc parts()",
		}, map[string]string{"Widget.color": `"RED"`}},
		{"a union member", []string{"Exact: name == \"\"", ""}, map[string]string{"Round.exact": ""}},
		{"a statement that writes the zero value", []string{"p.Spare = true", "p.Spare = false"}, map[string]string{"Part.spare": "false"}},
		{"a helper wrapping a constant", []string{"Note: &name", `Note: ptr("x")`, "type model", "func ptr(s string) *string { return &s }\n\ntype model"}, map[string]string{"Widget.note": `"x"`}},
		{"a call taking a constant", []string{"Name: name, ", `Name: look("x"), `, "type model", "func look(s string) string { return s + s }\n\ntype model"}, nil},
		{"set through an expression with no type", []string{"Name: name, ", "", "w.Next = &w", "w.Next = &w\n\tfor _, x := range list.Of(w) {\n\t\tx.Name = name\n\t}"}, nil},
		{"set by address", []string{"Name: name, ", "", "w.Next = &w", "w.Next = &w\n\tscan(&w.Name)", "type model", "func scan(*string) {}\n\ntype model"}, nil},
		{"set by element, dereference, loop and increment", []string{
			"Parts: parts()", "Parts: []api.Part{}", "Note: &name", "Note: nil", "Name: name, ", "",
			"w.Next = &w", "w.Next = &w\n\tw.Parts[0] = api.Part{}\n\t*(w.Note) = name\n\tfor _, w.Name = range []string{name} {\n\t}",
			"Size: size()", "", "p.Spare = true", "p.Spare = true\n\tp.Size++",
		}, nil},
		{"decoded into", []string{"Owner: &api.Owner{Email: name}", "Owner: &api.Owner{}", "w.Next = &w", "w.Next = &w\n\t_ = json.Unmarshal(nil, w.Owner)"}, map[string]string{"Owner.email": ""}},
		{"declared and never filled", []string{"w.Next = &w", "w.Next = &w\n\tvar s api.Settings\n\t_ = s", "_ = api.WidgetSettings200JSONResponse(m)", "_ = m"}, map[string]string{"Settings.limit": ""}},
		{"a type no code builds", []string{"_ = api.WidgetSettings200JSONResponse(m)", "_ = m"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src := handler
			for i := 0; i < len(tc.edit); i += 2 {
				if !strings.Contains(src, tc.edit[i]) {
					t.Fatalf("the fixture lacks %q", tc.edit[i])
				}
				src = strings.Replace(src, tc.edit[i], tc.edit[i+1], 1)
			}
			var got map[string]string
			for _, u := range read(t, tree(map[string]string{handlerFile: src})).Unset {
				if got == nil {
					got = map[string]string{}
				}
				got[u.Name()] = u.Value
				if len(u.Operations) != 1 {
					t.Errorf("%s occurs in %q", u.Name(), u.Operations)
				}
			}
			if d := cmp.Diff(tc.want, got); d != "" {
				t.Errorf("unset (-want +got):\n%s", d)
			}
		})
	}
}

func TestUnitReadErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		edit   map[string]string
		remove string
		want   error
	}{
		"no app":            {remove: appFile},
		"app not Go":        {edit: map[string]string{appFile: "package"}},
		"handler not Go":    {edit: map[string]string{handlerFile: "package widgets\n\nfunc {"}},
		"bad build tag":     {edit: map[string]string{handlerFile: "//go:build (\n\npackage widgets\n"}},
		"no server":         {edit: map[string]string{appFile: strings.Replace(app, "apiServer", "server", 1)}, want: apiusage.ErrLayout},
		"no stubs":          {remove: stubFile, want: apiusage.ErrLayout},
		"no generated code": {edit: map[string]string{appFile: "package app\n\ntype apiServer struct{}\n"}, want: apiusage.ErrLayout},
	} {
		t.Run(name, func(t *testing.T) {
			files := tree(tc.edit)
			delete(files, tc.remove)
			if tc.remove == appFile {
				delete(files, "internal/app/router_test.go")
				delete(files, "internal/app/router_darwin.go")
				delete(files, "internal/app/README.md")
			}
			_, err := apiusage.Read(files)
			if err == nil || tc.want != nil && !errors.Is(err, tc.want) {
				t.Errorf("error %v, want %v", err, tc.want)
			}
		})
	}
}

// TestUnitReadProduct proves Read against the product itself, whose layout
// it names: a renamed server or package would otherwise leave every
// operation handled and no field unset.
func TestUnitReadProduct(t *testing.T) {
	u, err := apiusage.Read(repofiles.FS(t, "."))
	if err != nil {
		t.Fatal(err)
	}
	handled := 0
	for _, ok := range u.Handled {
		if ok {
			handled++
		}
	}
	if handled < 400 {
		t.Errorf("%d operations are handled", handled)
	}
	if !slices.ContainsFunc(u.Unset, func(f apiusage.Unset) bool { return f.Name() == "Stack.administrative" }) {
		t.Error("Stack.administrative, which reads back false, is not unset")
	}
}
