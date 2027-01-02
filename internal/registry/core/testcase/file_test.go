package testcase

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// TestUnitModuleTestCasesFromConfigurationFile checks that a module's
// test cases are read from its configuration file in file order, each
// with the runtime keys of test_defaults under its own, and that a case
// with no name, a repeated or unknown id, a dependency cycle or a
// negative that is no boolean is refused naming the key.
//
// ref: report 15 § 4
func TestUnitModuleTestCasesFromConfigurationFile(t *testing.T) {
	t.Run("defaults under each case", func(t *testing.T) {
		f, err := ParseFile([]byte(`
test_defaults:
  runner_image: a
  environment:
    TF_VAR_region: eu
tests:
  - name: plain
  - name: broken
    negative: true
    id: b
    project_root: examples/basic
    runner_image: c
  - name: after
    depends_on: [b]
`))
		if err != nil {
			t.Fatalf("ParseFile = %v", err)
		}
		defaults := map[string]any{"runner_image": "a", "environment": map[string]any{"TF_VAR_region": "eu"}}
		want := []Case{
			{Name: "plain", Settings: defaults},
			{Name: "broken", ID: "b", Negative: true, Settings: map[string]any{
				"runner_image": "c", "project_root": "examples/basic",
				"environment": map[string]any{"TF_VAR_region": "eu"},
			}},
			{Name: "after", DependsOn: []string{"b"}, Settings: defaults},
		}
		if !reflect.DeepEqual(f.Tests, want) {
			t.Errorf("Tests = %#v\nwant %#v", f.Tests, want)
		}
	})
	t.Run("hooks", func(t *testing.T) {
		f, err := ParseFile([]byte(`
test_defaults:
  before_init: ["echo d"]
  after_run: ["echo e"]
tests:
  - name: inherits
  - name: own
    before_init: ["echo own"]
`))
		if err != nil {
			t.Fatalf("ParseFile = %v", err)
		}
		want := []Case{
			{Name: "inherits", Settings: map[string]any{"before_init": []any{"echo d"}, "after_run": []any{"echo e"}}},
			{Name: "own", Settings: map[string]any{"before_init": []any{"echo own"}, "after_run": []any{"echo e"}}},
		}
		if !reflect.DeepEqual(f.Tests, want) {
			t.Errorf("Tests = %#v\nwant %#v", f.Tests, want)
		}
	})
	t.Run("no tests", func(t *testing.T) {
		f, err := ParseFile([]byte("module_version: 0.1.0\n"))
		if err != nil || len(f.Tests) != 0 {
			t.Errorf("ParseFile = %#v, %v; want no test case", f.Tests, err)
		}
	})
	t.Run("names alike", func(t *testing.T) {
		f, err := ParseFile([]byte("tests:\n  - name: same\n  - name: same\n"))
		if err != nil || len(f.Tests) != 2 {
			t.Errorf("ParseFile = %#v, %v; want both cases", f.Tests, err)
		}
	})
	for name, c := range map[string]struct{ file, key string }{
		"no name":         {"tests:\n  - id: a\n", "name"},
		"one id twice":    {"tests:\n  - {name: x, id: a}\n  - {name: y, id: a}\n", "id"},
		"unknown id":      {"tests:\n  - {name: x, depends_on: [nope]}\n", "depends_on"},
		"cycle":           {"tests:\n  - {name: x, id: a, depends_on: [b]}\n  - {name: y, id: b, depends_on: [a]}\n", "depends_on"},
		"negative string": {"tests:\n  - {name: x, negative: \"yes\"}\n", "negative"},
		"tests a mapping": {"tests: {name: x}\n", "tests"},
		"defaults a list": {"test_defaults: [a]\ntests:\n  - name: x\n", "test_defaults"},
		"case a string":   {"tests:\n  - plain\n", "tests[0]"},
		"name a list":     {"tests:\n  - {name: [x]}\n", "name"},
		"id null":         {"tests:\n  - {name: x, id: null}\n", "id"},
		"depends a word":  {"tests:\n  - {name: x, depends_on: a}\n", "depends_on"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseFile([]byte(c.file))
			te, ok := errors.AsType[*TestsError](err)
			if !ok {
				t.Fatalf("ParseFile = %v, want a *TestsError", err)
			}
			if !strings.HasPrefix(te.Key, "test") || !strings.Contains(te.Key, c.key) {
				t.Errorf("the refusal names %q, want a key under tests naming %s", te.Key, c.key)
			}
			if te.Error() != te.Key+": "+te.Message {
				t.Errorf("the refusal reads %q", te.Error())
			}
		})
	}
	t.Run("files that do not hold", func(t *testing.T) {
		if _, err := ParseFile([]byte("tests: [")); !errors.Is(err, ErrMalformed) {
			t.Errorf("ParseFile of no YAML = %v, want ErrMalformed", err)
		}
		_, err := ParseFile([]byte("version: 3\n"))
		if ve, ok := errors.AsType[*VersionError](err); !ok || ve.Error() != `"3" is not a valid module config version` {
			t.Errorf("ParseFile of version 3 = %v, want a *VersionError", err)
		}
	})
}
