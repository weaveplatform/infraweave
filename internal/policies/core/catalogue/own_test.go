package catalogue

import (
	"encoding/json"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/open-policy-agent/opa/v1/ast"
	"github.com/open-policy-agent/opa/v1/tester"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/rego"
)

func TestUnitARunIsSentToTeamsByTheTemplate(t *testing.T) {
	rows, err := All()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(rows, func(r Template) bool { return r.Slug == "teams-channels-with-labels" })
	if i < 0 {
		t.Fatal("the catalogue has no template for Microsoft Teams")
	}
	row := rows[i]
	if _, err := kernel.ParseULID(row.ID); err != nil || row.Type != rego.Notification || row.Engine != rego.V1 || !strings.HasPrefix(row.Body, "package infraweave\n") {
		t.Errorf("the template is %+v: %v", row, err)
	}
	engine, err := rego.New(rego.Defaults())
	if err != nil {
		t.Fatal(err)
	}
	out, err := engine.Evaluate(t.Context(), rego.Request{
		Policy: rego.Policy{Type: row.Type, Engine: row.Engine, Body: row.Body},
		Input:  json.RawMessage(`{"run_updated":{"stack":{"labels":["teams:19:ops@thread.tacv2","prod"]},"run":{"type":"TRACKED"}}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Teams []map[string]string `json:"teams"`
	}
	if err := json.Unmarshal(out.Decision, &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Teams) != 1 || got.Teams[0]["channel_id"] != "19:ops@thread.tacv2" {
		t.Errorf("the run is sent to %v", got.Teams)
	}
}

// Each template of our own comes with Rego tests, as the pinned ones do.
func TestUnitOurOwnTemplatesPassTheirTests(t *testing.T) {
	files, err := fs.Glob(own, "own/examples/*/*_test.rego")
	if err != nil || len(files) != ownServed {
		t.Fatalf("%d templates have %d files of tests: %v", ownServed, len(files), err)
	}
	for _, name := range files {
		modules := map[string]*ast.Module{}
		for _, file := range []string{name, strings.TrimSuffix(name, "_test.rego") + ".rego"} {
			raw, err := own.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if modules[file], err = ast.ParseModuleWithOpts(file, string(raw), ast.ParserOptions{RegoVersion: ast.RegoV1}); err != nil {
				t.Fatal(err)
			}
		}
		results, err := tester.NewRunner().SetDefaultRegoVersion(ast.RegoV1).SetModules(modules).RunTests(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		ran := 0
		for result := range results {
			ran++
			if !result.Pass() {
				t.Errorf("%s: %s", name, result)
			}
		}
		if ran == 0 {
			t.Errorf("%s holds no test", name)
		}
	}
}

func TestUnitTwoTemplatesOfOneIDAreRefused(t *testing.T) {
	if _, err := join(func() ([]Template, error) { return load(upstream) }, func() ([]Template, error) { return load(upstream) }); err == nil {
		t.Error("a catalogue holds a template twice")
	}
	if _, err := join(func() ([]Template, error) { return load(fstest.MapFS{}) }); err == nil {
		t.Error("a catalogue is served without its templates")
	}
}
