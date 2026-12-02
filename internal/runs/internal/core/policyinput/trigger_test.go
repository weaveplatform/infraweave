package policyinput

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
)

// chainStore is a snapshotStore that reads a trigger chain too.
type chainStore struct {
	snapshotStore
	chain []policyapi.TriggerFacts
	err   error
}

func (s chainStore) TriggerChain(context.Context, lifecycle.Run) ([]policyapi.TriggerFacts, error) {
	return s.chain, s.err
}

// TestUnitSnapshotCarriesTheTriggerChain reads the chain of a store that
// has one into the run's facts, known and null when empty, and leaves it
// unknown for a store that reads none.
func TestUnitSnapshotCarriesTheTriggerChain(t *testing.T) {
	run := lifecycle.Run{ID: kernel.NewULID()}
	up := []policyapi.TriggerFacts{{Run: kernel.NewULID(), Stack: "network"}}
	for name, tc := range map[string]struct {
		store Store
		want  policyapi.Fact[[]policyapi.TriggerFacts]
	}{
		"chain":    {chainStore{snapshotStore{run: run}, up, nil}, policyapi.Fact[[]policyapi.TriggerFacts]{Known: true, Value: &up}},
		"empty":    {chainStore{snapshotStore{run: run}, []policyapi.TriggerFacts{}, nil}, policyapi.Fact[[]policyapi.TriggerFacts]{Known: true}},
		"no chain": {snapshotStore{run: run}, policyapi.Fact[[]policyapi.TriggerFacts]{}},
	} {
		t.Run(name, func(t *testing.T) {
			err := tx.Do(t.Context(), beginner{}, tx.Options{}, func(ctx context.Context) error {
				snapshot, err := Read(ctx, tc.store, kernel.NewAccountID(), run.ID)
				if err != nil {
					return err
				}
				got := Facts(snapshot, snapshot.Environment, policyapi.Fact[[]policyapi.ChangeFacts]{}).Trigger
				if got.Known != tc.want.Known || (got.Value == nil) != (tc.want.Value == nil) ||
					got.Value != nil && !slices.Equal(*got.Value, *tc.want.Value) {
					t.Errorf("trigger = %+v, want %+v", got, tc.want)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
		})
	}
	err := tx.Do(t.Context(), beginner{}, tx.Options{}, func(ctx context.Context) error {
		_, err := Read(ctx, chainStore{snapshotStore{run: run}, nil, errRead}, kernel.NewAccountID(), run.ID)
		return err
	})
	if !errors.Is(err, errRead) {
		t.Errorf("a failing chain read: %v", err)
	}
}
