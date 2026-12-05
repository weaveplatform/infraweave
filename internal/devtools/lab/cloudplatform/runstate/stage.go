package runstate

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
)

// Up applies a stage with remote state. It saves the inputs and journals the
// intent before apply so cleanup can resume on a new runner even if the
// original process dies during apply.
func (r Root) Up(ctx context.Context, stage *terraform.Stage, u terraform.Up) (json.RawMessage, error) {
	if u.Variables == nil {
		return nil, fmt.Errorf("%w: a cloud Terraform stage requires explicit variables", ErrRecovery)
	}
	r.Configure(stage)
	applying, applied := u.Applying, u.Applied
	u.Applying = func() error {
		raw, err := os.ReadFile(filepath.Join(stage.Directory, terraform.VariablesFile)) //nolint:gosec // the stage's own private input file
		if err != nil {
			return fmt.Errorf("%w: read the saved Terraform inputs", ErrRecovery)
		}
		if err := r.PutInputs(ctx, raw); err != nil {
			return err
		}
		if err := r.checkpoint(ctx, "pending", "applying"); err != nil {
			return err
		}
		if applying != nil {
			return applying()
		}
		return nil
	}
	u.Applied = func() error {
		if err := r.checkpoint(ctx, "applying", "applied"); err != nil {
			return err
		}
		if applied != nil {
			return applied()
		}
		return nil
	}
	out, err := stage.Up(ctx, u)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", r.cloud, r.name, err)
	}
	return out, nil
}

// Restore initializes a stage on a fresh runner from its durable inputs and
// the original Terraform backend. The caller still verifies the owner and
// provider readback during teardown.
func (r Root) Restore(ctx context.Context, stage *terraform.Stage) error {
	r.Configure(stage)
	raw, err := r.LoadInputs(ctx)
	if err != nil {
		return err
	}
	if err := evidence.WritePrivate(filepath.Join(stage.Directory, terraform.VariablesFile), raw); err != nil {
		return fmt.Errorf("%w: restore private Terraform inputs", ErrRecovery)
	}
	if err := stage.Init(ctx); err != nil {
		return fmt.Errorf("initialize %s %s for cleanup: %w", r.cloud, r.name, err)
	}
	return nil
}

func (r Root) checkpoint(ctx context.Context, before, after string) error {
	return r.run.UpdateCloud(ctx, r.cloud, func(entry *journal.Cloud) error {
		if entry.Stages[r.name] != before {
			return fmt.Errorf("%w: %s %s must be %s", ErrChanged, r.cloud, r.name, before)
		}
		entry.Stages[r.name] = after
		return nil
	})
}

// UpdateCloud checkpoints one cloud without racing other roots of this run.
func (r Run) UpdateCloud(ctx context.Context, name string, update func(*journal.Cloud) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	j, tag, err := r.LoadJournal(ctx)
	if err != nil {
		return err
	}
	if j.TeardownVerified {
		return fmt.Errorf("%w: teardown has already been verified", ErrChanged)
	}
	entry := j.Clouds[name]
	if entry == nil {
		return fmt.Errorf("%w: %s", journal.ErrUnknownCloud, name)
	}
	if err := update(entry); err != nil {
		return err
	}
	_, err = r.PutJournal(ctx, j, tag)
	return err
}
