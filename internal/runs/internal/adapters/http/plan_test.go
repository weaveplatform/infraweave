package http

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/evidence"
)

// TestUnitPlanOutcomeAnswersItsMessages checks that a run's plan outcome
// answers each kind of message under its own name.
func TestUnitPlanOutcomeAnswersItsMessages(t *testing.T) {
	id := kernel.NewULID()
	got, err := json.Marshal(planOutcomesOf([]evidence.PlanOutcome{{
		ID: id, CreatedAt: time.Unix(1700000000, 0),
		Deny: []string{"no"}, Warn: []string{"mind"}, Info: []string{"note"},
	}}))
	want := `[{"createdAt":1700000000,"deny":["no"],"id":"` + id.String() + `","info":["note"],"warn":["mind"]}]`
	if err != nil || string(got) != want {
		t.Errorf("outcomes %s, want %s (%v)", got, want, err)
	}
}
