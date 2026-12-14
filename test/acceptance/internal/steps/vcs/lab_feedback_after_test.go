package vcs

import (
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

func TestUnitLiveLabAfterReportsOnlyItsOwnFailure(t *testing.T) {
	s := &liveLabSteps{w: &harness.World{IDs: map[string]string{}}}
	failed := errors.New("the scenario's step failed")
	if _, err := s.after(t.Context(), nil, failed); err != nil {
		t.Fatal("the hook repeated the scenario's failure, which godog already carries", err)
	}
}
