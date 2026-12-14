package harness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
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
