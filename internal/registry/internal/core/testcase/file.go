package testcase

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"gopkg.in/yaml.v3"

	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// ErrMalformed refuses a configuration file that is no YAML mapping.
var ErrMalformed = errors.New("malformed module configuration yaml")

// VersionError refuses a configuration file whose version key is neither
// 1 nor 2; Version is the key's value as written.
type VersionError struct{ Version string }

func (e *VersionError) Error() string {
	return fmt.Sprintf("%q is not a valid module config version", e.Version)
}

// TestsError refuses a configuration file whose test cases do not hold:
// Key is the refused key, such as tests[1].id, and Message why.
type TestsError struct{ Key, Message string }

func (e *TestsError) Error() string { return e.Key + ": " + e.Message }

// File is what the registry reads of a module's configuration file: the
// number a release takes when its caller gives none, empty when the file
// names none, and its test cases in file order.
type File struct {
	ModuleVersion string
	Tests         []Case
}

// Case is one test case: its name, its ID, empty when it names none,
// whether it is negative, so it passes when its run fails, the IDs of the
// cases it waits for, and its runtime settings, each key its own or, when
// it sets none, test_defaults'.
type Case struct {
	Name      string
	ID        string
	Negative  bool
	DependsOn []string
	Settings  map[string]any
}

// fileDoc is the file's keys the registry reads.
type fileDoc struct {
	Version       yaml.Node `yaml:"version"`
	ModuleVersion yaml.Node `yaml:"module_version"` //nolint:tagliatelle // the configuration file's spelling
	TestDefaults  yaml.Node `yaml:"test_defaults"`  //nolint:tagliatelle // as above
	Tests         yaml.Node `yaml:"tests"`
}

// ParseFile reads data, a module's .infraweave/config.yml. A file that is
// no YAML mapping is an error wrapping ErrMalformed with the parser's
// message, one whose version is neither 1 nor 2 a *VersionError, and one
// whose test cases do not hold a *TestsError.
//
// ref: Spacelift as observed, 2026-12-20: each refused, no version recorded
// ref: report 15 § 4
func ParseFile(data []byte) (File, error) {
	var doc fileDoc
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return File{}, fmt.Errorf("%w: %w", ErrMalformed, err)
	}
	if doc.Version.Kind != 0 && doc.Version.Value != "1" && doc.Version.Value != "2" {
		return File{}, &VersionError{Version: doc.Version.Value}
	}
	tests, err := parseTests(&doc.TestDefaults, &doc.Tests)
	if err != nil {
		return File{}, err
	}
	return File{ModuleVersion: doc.ModuleVersion.Value, Tests: tests}, nil
}

// runtimeKey reports a runtime setting a test case or test_defaults
// sets, as a stack's entry sets it.
func runtimeKey(key string) bool {
	return slices.Contains(stacksapi.HookPhases, key) || slices.Contains([]string{
		"environment", "project_root", "runner_image", "terraform_version", "opentofu_version",
		"terraform_workflow_tool", "git_sparse_checkout_paths", "opentofu", "terragrunt",
	}, key)
}

// settings are the runtime keys of node, a mapping, decoded; a key
// outside them is left out.
func settings(node *yaml.Node, key string) (map[string]any, error) {
	if node.Kind == 0 {
		return map[string]any{}, nil
	}
	var raw map[string]any
	if node.Kind != yaml.MappingNode || node.Decode(&raw) != nil {
		return nil, &TestsError{Key: key, Message: "must be a mapping"}
	}
	out := map[string]any{}
	for k, v := range raw {
		if runtimeKey(k) {
			out[k] = v
		}
	}
	return out, nil
}

// caseDoc is a test case's keys beside its runtime settings.
type caseDoc struct {
	Name      yaml.Node `yaml:"name"`
	ID        yaml.Node `yaml:"id"`
	Negative  yaml.Node `yaml:"negative"`
	DependsOn yaml.Node `yaml:"depends_on"` //nolint:tagliatelle // the configuration file's spelling
}

// parseTests reads the cases of tests, each over defaults. A name is
// required and need not be unique; an ID is unique, and depends_on names
// IDs, with no cycle among them.
//
// ref: report 15 § 4, "Uniqueness is not checked"
func parseTests(defaults, tests *yaml.Node) ([]Case, error) {
	if tests.Kind == 0 {
		return nil, nil
	}
	if tests.Kind != yaml.SequenceNode {
		return nil, &TestsError{Key: "tests", Message: "must be a list"}
	}
	base, err := settings(defaults, "test_defaults")
	if err != nil {
		return nil, err
	}
	out := make([]Case, 0, len(tests.Content))
	ids := map[string]int{}
	for i, node := range tests.Content {
		key := fmt.Sprintf("tests[%d]", i)
		own, err := settings(node, key)
		if err != nil {
			return nil, err
		}
		var doc caseDoc
		_ = node.Decode(&doc) // a mapping, as settings checked
		c := Case{Settings: maps.Clone(base)}
		maps.Copy(c.Settings, own)
		if c.Name, err = text(&doc.Name, key+".name"); err != nil {
			return nil, err
		} else if c.Name == "" {
			return nil, &TestsError{Key: key + ".name", Message: "is required"}
		}
		if c.ID, err = text(&doc.ID, key+".id"); err != nil {
			return nil, err
		}
		if c.ID != "" {
			if _, seen := ids[c.ID]; seen {
				return nil, &TestsError{Key: key + ".id", Message: fmt.Sprintf("%q names another test case", c.ID)}
			}
			ids[c.ID] = i
		}
		if doc.Negative.Kind != 0 && (doc.Negative.Kind != yaml.ScalarNode || doc.Negative.Tag != "!!bool" ||
			doc.Negative.Decode(&c.Negative) != nil) {
			return nil, &TestsError{Key: key + ".negative", Message: "must be a boolean"}
		}
		if doc.DependsOn.Kind != 0 && (doc.DependsOn.Kind != yaml.SequenceNode || doc.DependsOn.Decode(&c.DependsOn) != nil) {
			return nil, &TestsError{Key: key + ".depends_on", Message: "must be a list of test case IDs"}
		}
		out = append(out, c)
	}
	if err := checkDependencies(out, ids); err != nil {
		return nil, err
	}
	return out, nil
}

// text is node's string, empty when absent.
func text(node *yaml.Node, key string) (string, error) {
	if node.Kind == 0 {
		return "", nil
	}
	if node.Kind != yaml.ScalarNode || node.Tag == "!!null" {
		return "", &TestsError{Key: key, Message: "must be a string"}
	}
	return node.Value, nil
}

// checkDependencies refuses a depends_on that names no case's ID, and a
// cycle among the cases.
func checkDependencies(cases []Case, ids map[string]int) error {
	for i, c := range cases {
		for _, d := range c.DependsOn {
			if _, ok := ids[d]; !ok {
				return &TestsError{Key: fmt.Sprintf("tests[%d].depends_on", i), Message: fmt.Sprintf("%q names no test case", d)}
			}
		}
	}
	const (
		unvisited = iota
		visiting
		done
	)
	state := make([]int, len(cases))
	var visit func(int) bool
	visit = func(i int) bool {
		switch state[i] {
		case visiting:
			return false
		case done:
			return true
		}
		state[i] = visiting
		for _, d := range cases[i].DependsOn {
			if !visit(ids[d]) {
				return false
			}
		}
		state[i] = done
		return true
	}
	for i := range cases {
		if !visit(i) {
			return &TestsError{Key: fmt.Sprintf("tests[%d].depends_on", i), Message: "the test cases depend on each other in a cycle"}
		}
	}
	return nil
}
