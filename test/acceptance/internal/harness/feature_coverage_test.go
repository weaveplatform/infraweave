package harness

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/cucumber/godog"
	"github.com/cucumber/godog/formatters"
	messages "github.com/cucumber/messages/go/v34"

	"github.com/weaveplatform/infraweave/test/repofiles"
)

const harnessPackage = "github.com/weaveplatform/infraweave/test/acceptance/internal/harness"

type stepsHolder struct{}

func (stepsHolder) method() error { return nil }

func TestUnitFeatureCoverCreatesOneDirectoryPerFeature(t *testing.T) {
	cover := t.TempDir()
	for _, uri := range []string{"features/stacks/stack_create.feature", "features/auth/sessions.feature"} {
		dir, err := FeatureCover(cover, uri)
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join(cover, FeatureCoverDir, filepath.FromSlash(uri)); dir != want {
			t.Errorf("FeatureCover(%q) = %s, want %s", uri, dir, want)
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			t.Errorf("FeatureCover(%q) made no directory: %v", uri, err)
		}
	}
}

func TestUnitFeatureCoverRefusesPathsOutsideTheCoverageDirectory(t *testing.T) {
	for _, uri := range []string{"", "/features/a.feature", "../a.feature", "features/../../a.feature", "..", "features//a.feature"} {
		if _, err := FeatureCover(t.TempDir(), uri); !errors.Is(err, ErrFeaturePath) {
			t.Errorf("FeatureCover(%q) = %v, want ErrFeaturePath", uri, err)
		}
	}
}

func TestUnitUnrecordedRunWritesEverythingToTheSuiteDirectory(t *testing.T) {
	s := &Suite{CoverDir: t.TempDir()}
	shared, err := s.sharedCover()
	if err != nil || shared != s.CoverDir {
		t.Errorf("sharedCover() = %s, %v; want %s", shared, err, s.CoverDir)
	}
	scenario, err := s.scenarioCover("features/a.feature")
	if err != nil || scenario != s.CoverDir {
		t.Errorf("scenarioCover() = %s, %v; want %s", scenario, err, s.CoverDir)
	}
	if entries, _ := os.ReadDir(s.CoverDir); len(entries) != 0 {
		t.Errorf("an unrecorded run made %v in the coverage directory", entries)
	}
}

func TestUnitRecordedRunSeparatesFeaturesFromSharedProcesses(t *testing.T) {
	s := &Suite{CoverDir: t.TempDir(), recordFeatures: true}
	shared, err := s.sharedCover()
	if err != nil || shared != filepath.Join(s.CoverDir, SharedCoverDir) {
		t.Errorf("sharedCover() = %s, %v", shared, err)
	}
	a, err := s.scenarioCover("features/a/one.feature")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.scenarioCover("features/b/two.feature")
	if err != nil {
		t.Fatal(err)
	}
	if a == b || a == shared || a != filepath.Join(s.CoverDir, FeatureCoverDir, "features", "a", "one.feature") {
		t.Errorf("features share or escape directories: %s, %s, shared %s", a, b, shared)
	}
	if _, err := s.scenarioCover("../escape.feature"); !errors.Is(err, ErrFeaturePath) {
		t.Errorf("scenarioCover(../escape.feature) = %v, want ErrFeaturePath", err)
	}
	unwritable := &Suite{CoverDir: filepath.Join(t.TempDir(), "file"), recordFeatures: true}
	if err := os.WriteFile(unwritable.CoverDir, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := unwritable.sharedCover(); err == nil {
		t.Error("sharedCover() under a file succeeded")
	}
	if _, err := unwritable.scenarioCover("features/a.feature"); err == nil {
		t.Error("scenarioCover() under a file succeeded")
	}
}

func TestUnitRecordFeaturesReadsTheEnvironment(t *testing.T) {
	t.Setenv(EnvFeatureCoverage, "1")
	if !recordFeatures() {
		t.Error("recordFeatures() = false with 1")
	}
	t.Setenv(EnvFeatureCoverage, "true")
	if recordFeatures() {
		t.Error("recordFeatures() = true with true")
	}
}

func TestUnitStepPackageNamesTheDeclaringPackage(t *testing.T) {
	closure := func() error { return nil }
	for name, tc := range map[string]struct {
		handler any
		want    string
	}{
		"function":     {TestUnitStepPackageNamesTheDeclaringPackage, harnessPackage},
		"closure":      {closure, harnessPackage},
		"method value": {stepsHolder{}.method, harnessPackage},
		"other module": {bytes.NewReader, "bytes"},
		"nested path":  {filepath.Join, "path/filepath"},
		"not a func":   {"text", ""},
		"nil func":     {(func())(nil), ""},
	} {
		if got := StepPackage(tc.handler); got != tc.want {
			t.Errorf("%s: StepPackage = %q, want %q", name, got, tc.want)
		}
	}
}

func TestUnitFeatureStepsRecordsEachFeaturesStepPackages(t *testing.T) {
	var out bytes.Buffer
	f := newFeatureSteps(&out)
	f.TestRunStarted()
	f.Feature(nil, "", nil)
	one := &messages.Pickle{Uri: "features/a/one.feature"}
	two := &messages.Pickle{Uri: filepath.FromSlash("features/b/two.feature")}
	step := &messages.PickleStep{}
	f.Pickle(one)
	f.Defined(one, step, &formatters.StepDefinition{Handler: filepath.Join})
	f.Defined(one, step, &formatters.StepDefinition{Handler: bytes.NewReader})
	f.Defined(one, step, &formatters.StepDefinition{Handler: filepath.Base})
	f.Defined(two, step, &formatters.StepDefinition{Handler: bytes.NewReader})
	f.Defined(two, step, nil)
	f.Defined(two, step, &formatters.StepDefinition{Handler: "not a func"})
	f.Passed(one, step, nil)
	f.Skipped(one, step, nil)
	f.Undefined(one, step, nil)
	f.Pending(one, step, nil)
	f.Failed(one, step, nil, nil)
	f.Ambiguous(one, step, nil, nil)
	f.Summary()
	var got map[string][]string
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{
		"features/a/one.feature": {"bytes", "path/filepath"},
		"features/b/two.feature": {"bytes"},
	}
	if len(got) != len(want) || !slices.Equal(got["features/a/one.feature"], want["features/a/one.feature"]) ||
		!slices.Equal(got["features/b/two.feature"], want["features/b/two.feature"]) {
		t.Errorf("feature steps = %v, want %v", got, want)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestUnitFeatureStepsReportsAWriteFailure(t *testing.T) {
	f := newFeatureSteps(failingWriter{})
	f.Defined(&messages.Pickle{Uri: "features/a.feature"}, nil, &formatters.StepDefinition{Handler: filepath.Join})
	f.Summary()
}

func TestUnitFeatureStepsFormatterAttributesOutlinesAndBackgrounds(t *testing.T) {
	file := filepath.Join(t.TempDir(), FeatureStepsFile)
	status := godog.TestSuite{
		ScenarioInitializer: func(sc *godog.ScenarioContext) {
			sc.Step(`^a background$`, func() error { return nil })
			sc.Step(`^the number (\d+)$`, func(int) error { return nil })
			sc.Step(`^a plain step unsetting (\S+)$`, os.Unsetenv)
		},
		Options: &godog.Options{
			Format: featureStepsFormat + ":" + file,
			FeatureContents: []godog.Feature{
				{Name: "features/outline.feature", Contents: []byte(
					"Feature: outline\n  Background:\n    Given a background\n" +
						"  Scenario Outline: numbers\n    Then the number <n>\n    Examples:\n      | n |\n      | 1 |\n      | 2 |\n")},
				{Name: "features/plain.feature", Contents: []byte("Feature: plain\n  Scenario: plain\n    Given a plain step unsetting INFRAWEAVE_ACCEPT_UNSET_BY_TEST\n")},
			},
			Strict:      true,
			Concurrency: 2,
		},
	}.Run()
	if status != 0 {
		t.Fatalf("godog status %d", status)
	}
	raw, err := repofiles.Read(t, file)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string][]string
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got["features/outline.feature"], []string{harnessPackage}) {
		t.Errorf("outline steps = %v, want [%s]", got["features/outline.feature"], harnessPackage)
	}
	if !slices.Equal(got["features/plain.feature"], []string{"os"}) {
		t.Errorf("plain steps = %v, want [os]", got["features/plain.feature"])
	}
}
