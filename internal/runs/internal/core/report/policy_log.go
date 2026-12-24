package report

import (
	"context"
	"fmt"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
)

// planPolicyLog is what a planning log says of result: how many plan
// policies were evaluated, then each message, information before warnings
// before denials. It is empty when none is attached.
//
// ref: Spacelift as observed, 2026-12-24: a plan policy's info and warn end the planning log
func planPolicyLog(result policyapi.Evaluation) string {
	if !result.HasPolicies || result.Plan == nil {
		return ""
	}
	noun := "policies"
	if len(result.Receipts) == 1 {
		noun = "policy"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Evaluated %d plan %s\n", len(result.Receipts), noun)
	for _, set := range []struct {
		name     string
		messages []string
	}{{"info", result.Plan.Info}, {"warning", result.Plan.Warn}, {"denial", result.Plan.Deny}} {
		for _, message := range set.messages {
			fmt.Fprintf(&b, "Plan policy %s: %s\n", set.name, message)
		}
	}
	return b.String()
}

// logPlanPolicies ends run's planning log with what its plan policies said,
// as the chunk after the worker's last. The object's name is new each time:
// its row outlives a report that rolls back, and the worker's next attempt
// could not write the same key again.
func (s *Service) logPlanPolicies(ctx context.Context, run lifecycle.Run, result policyapi.Evaluation) error {
	text := planPolicyLog(result)
	if text == "" {
		return nil
	}
	seq, err := s.d.Store.NextChunk(ctx, run, run.Version)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	object := key(run, "policies-"+kernel.NewULID().String())
	if _, err := s.d.Objects.Put(ctx, objectstore.RunLogs, object, strings.NewReader(text), int64(len(text))); err != nil {
		return fmt.Errorf("runs: write plan policy log: %w", err)
	}
	if err := s.d.Objects.Commit(ctx, objectstore.RunLogs, object); err != nil {
		return fmt.Errorf("runs: write plan policy log: %w", err)
	}
	at := s.d.Now().UTC()
	if err := s.d.Store.IndexChunk(ctx, run, Chunk{
		Version: run.Version, State: run.State, Seq: seq, Key: object, Bytes: int64(len(text)), FirstAt: at, LastAt: at,
	}); err != nil {
		return err //nolint:wrapcheck // the store names the write
	}
	return s.d.Store.CountChunks(ctx, run, run.Version, seq+1) //nolint:wrapcheck // as above
}
