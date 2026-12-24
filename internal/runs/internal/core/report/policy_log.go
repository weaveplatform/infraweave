package report

import (
	"context"
	"fmt"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/policyinput"
)

// planPolicyLog is what a planning log says of result: how many plan
// policies were evaluated, then each message, information before warnings
// before denials, and that a denial fails the run.
//
// ref: Spacelift as observed, 2026-12-24: the lines and their order, for a run no plan policy judges, one that warns and one that denies
func planPolicyLog(result policyapi.Evaluation) string {
	if !result.HasPolicies || result.Plan == nil {
		return "No plan policies to evaluate\n"
	}
	noun := "policies"
	if len(result.Receipts) == 1 {
		noun = "policy"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Evaluated %d plan %s\n", len(result.Receipts), noun)
	for _, set := range []struct {
		prefix   string
		messages []string
	}{
		{"Plan policy info: ", result.Plan.Info},
		{"Plan policy warning: ", result.Plan.Warn},
		{"Denied by policy: ", result.Plan.Deny},
	} {
		for _, message := range set.messages {
			b.WriteString(set.prefix + message + "\n")
		}
	}
	if result.Outcome == policyapi.Deny {
		b.WriteString("Failing the run as per plan policy\n")
	}
	return b.String()
}

// logPlanPolicies ends run's planning log with what its plan policies said,
// as the chunk after the worker's last. The object's name is new each time:
// its row outlives a report that rolls back, and the worker's next attempt
// could not write the same key again.
func (s *Service) logPlanPolicies(ctx context.Context, run lifecycle.Run, result policyapi.Evaluation) error {
	if _, judged := policyinput.Target(run); !judged || s.d.Policies == nil {
		return nil
	}
	text := planPolicyLog(result)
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
