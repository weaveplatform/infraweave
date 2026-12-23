package harness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// endRefusingTarget is the process target whose cleanup fails.
type endRefusingTarget struct {
	Target
	err error
}

func (t endRefusingTarget) end(context.Context, *World) error { return t.err }

func TestUnitScenarioEndKeepsTheTargetCleanupFailureBesideTheEvidence(t *testing.T) {
	cleanup := errors.New("target cleanup refused")
	for name, out := range map[string]func(t *testing.T) string{
		"evidence kept": func(t *testing.T) string { return t.TempDir() },
		"evidence refused": func(t *testing.T) string {
			file := filepath.Join(t.TempDir(), "out")
			if err := os.WriteFile(file, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			return file
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := &Suite{Out: out(t), target: endRefusingTarget{Target: Process, err: cleanup}}
			w := &World{Suite: s, Name: "a failed scenario", Dir: t.TempDir()}
			err := s.endScenario(t.Context(), w, errors.New("the scenario failed"))
			if !errors.Is(err, cleanup) {
				t.Fatal("the failed scenario's evidence hid its target cleanup's failure", err)
			}
			if name == "evidence refused" && (err == nil || !containsEvidenceFailure(err)) {
				t.Fatal("the target cleanup's failure hid the evidence's", err)
			}
			if _, statErr := os.Stat(w.Dir); !os.IsNotExist(statErr) {
				t.Fatal("the scenario's directory outlived its end", statErr)
			}
		})
	}
}

func containsEvidenceFailure(err error) bool {
	var path *os.PathError
	return errors.As(err, &path)
}

// orderedTarget is the process target whose cleanup records that it ran.
type orderedTarget struct {
	Target
	order *[]string
}

func (t orderedTarget) end(context.Context, *World) error {
	*t.order = append(*t.order, "target cleanup")
	return nil
}

func TestUnitScenarioEndRunsWhatWaitsForTheTargetCleanupAfterIt(t *testing.T) {
	var order []string
	s := &Suite{target: orderedTarget{Target: Process, order: &order}}
	w := StepWorld(t, s.target, nil)
	end, err := BeginStepWorld(t.Context(), t, w)
	if err != nil {
		t.Fatal(err)
	}
	w.AfterCleanup(func() { order = append(order, "first") })
	w.AfterCleanup(func() { order = append(order, "second") })
	if err := end(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := []string{"target cleanup", "first", "second"}
	if !slices.Equal(order, want) {
		t.Errorf("the scenario's end ran %v; want %v", order, want)
	}
	if err := s.endScenario(t.Context(), w, nil); err != nil || !slices.Equal(order, slices.Concat(want, []string{"target cleanup"})) {
		t.Errorf("a second end ran what waited again: %v, %v", order, err)
	}
}
