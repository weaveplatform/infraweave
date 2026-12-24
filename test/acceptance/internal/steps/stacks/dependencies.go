package stacks

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// stackDependencySteps seed the outputs a run of an upstream stack kept,
// and read a dependant's environment as its stack's view lists it.
type stackDependencySteps struct {
	w *harness.World
}

func (st *stackDependencySteps) register(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc, `^the run "(\w+)" kept its stack's output "(\w+)" as '([^']*)'( sensitive)?$`, st.keep)
	sc.Step(`^the answer's runtimeConfig lists "([^"]+)" as computed from the dependency on "([a-z0-9-]+)"$`,
		st.computed)
	sc.Step(`^the answer depends on "([a-z0-9-]+)", whose vendorConfig is of "(\w+)"$`, st.upstreamVendor)
}

// outputValue is the runs domain's sealed column of a stack output's
// value, which must match its pg adapter's, so a value sealed here opens
// there.
var outputValue = crypt.Column{
	Table: "stack_outputs", Name: "value_sealed", Key: []string{"account_id", "stack_id", "name"},
}

// keep writes value, JSON, as the output name of the stack of the run kept
// as run, written by that run and sealed to its row as the server seals
// it, sensitive when sensitive is set, as a run's apply keeps its outputs.
func (st *stackDependencySteps) keep(ctx context.Context, run, name, value, sensitive string) error {
	if !json.Valid([]byte(value)) {
		return fmt.Errorf("%w: output %s is not JSON: %s", harness.ErrStep, name, value)
	}
	keys, pool, err := st.w.Keyring(ctx)
	if err != nil {
		return err
	}
	defer pool.Close()
	var acct, stack kernel.ULID
	id := harness.UUIDOf(st.w.IDs[run])
	if err := pool.QueryRow(ctx, `SELECT account_id, stack_id FROM runs WHERE id = $1`, id).
		Scan(&acct, &stack); err != nil {
		return fmt.Errorf("%w: run %s: %w", harness.ErrStep, run, err)
	}
	sealed, err := keys.SealColumn(ctx, outputValue, []string{acct.UUID(), stack.UUID(), name}, []byte(value))
	if err != nil {
		return fmt.Errorf("seal output %s: %w", name, err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO stack_outputs (account_id, stack_id, name, run_id, value_sealed, sensitive)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (account_id, stack_id, name) DO UPDATE
		SET run_id = excluded.run_id, value_sealed = excluded.value_sealed, sensitive = excluded.sensitive`,
		acct, stack, name, id, sealed, sensitive != ""); err != nil {
		return fmt.Errorf("%w: keep output %s: %w", harness.ErrStep, name, err)
	}
	return nil
}

// computed checks that the last answer, a stack, lists name in its
// runtimeConfig as a computed element whose source is its dependency on
// the stack upstream, with no value.
func (st *stackDependencySteps) computed(name, upstream string) error {
	var stack struct {
		RuntimeConfig []struct {
			Element struct {
				ID      string  `json:"id"`
				Runtime bool    `json:"runtime"`
				Value   *string `json:"value"`
			} `json:"element"`
			StackDependency *struct {
				DependsOnStack struct {
					ID string `json:"id"`
				} `json:"dependsOnStack"`
			} `json:"stackDependency"`
		} `json:"runtimeConfig"`
	}
	body := st.w.Last().Body
	if err := json.Unmarshal(body, &stack); err != nil {
		return fmt.Errorf("%w: the answer is no stack: %w", harness.ErrStep, err)
	}
	for _, e := range stack.RuntimeConfig {
		if e.Element.ID != name {
			continue
		}
		if !e.Element.Runtime || e.Element.Value != nil || e.StackDependency == nil ||
			e.StackDependency.DependsOnStack.ID != upstream {
			return fmt.Errorf("%w: %s is listed as %+v", harness.ErrStep, name, e)
		}
		return nil
	}
	return fmt.Errorf("%w: runtimeConfig does not list %s: %s", harness.ErrStep, name, body)
}

// upstreamVendor checks that the last answer, a stack, depends on the
// stack upstream and names its vendor as kind.
func (st *stackDependencySteps) upstreamVendor(upstream, kind string) error {
	var stack struct {
		DependsOn []struct {
			DependsOnStack struct {
				ID           string `json:"id"`
				VendorConfig struct {
					Kind string `json:"kind"`
				} `json:"vendorConfig"`
			} `json:"dependsOnStack"`
		} `json:"dependsOn"`
	}
	body := st.w.Last().Body
	if err := json.Unmarshal(body, &stack); err != nil {
		return fmt.Errorf("%w: the answer is no stack: %w", harness.ErrStep, err)
	}
	for _, d := range stack.DependsOn {
		if d.DependsOnStack.ID == upstream && d.DependsOnStack.VendorConfig.Kind == kind {
			return nil
		}
	}
	return fmt.Errorf("%w: the stack does not depend on %s of %s: %s", harness.ErrStep, upstream, kind, body)
}
