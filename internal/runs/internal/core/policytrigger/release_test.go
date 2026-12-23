package policytrigger_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/evidence"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
)

// newReleaseFixture is the trigger fixture whose job names a release its
// one stack consumes the predecessor of.
func newReleaseFixture(t *testing.T, phase string) *triggerFixture {
	t.Helper()
	f := newTriggerFixture(t, phase)
	body, err := json.Marshal(lifecycle.PolicyTrigger{Module: kernel.NewULID(), Version: kernel.NewULID()})
	if err != nil {
		t.Fatal(err)
	}
	f.job.Payload = body
	if phase != "unbound releases" {
		f.service.BindModuleReleases(f)
	}
	return f
}

func (f *triggerFixture) Release(context.Context, kernel.AccountID, kernel.ULID, kernel.ULID) (policyapi.ModuleRelease, error) {
	if f.phase == "deleted version" {
		return policyapi.ModuleRelease{}, policyapi.ErrReleaseGone
	}
	return policyapi.ModuleRelease{
		Module: policyapi.ModuleFacts{ID: "terraform-aws-vpc"}, Consumers: []kernel.ULID{f.settings.ID},
	}, f.fail("release read")
}

func (f *triggerFixture) BuildModuleTriggerInput(context.Context, policyapi.ModuleTriggerFacts) (json.RawMessage, error) {
	return json.RawMessage(`{}`), f.fail("input projection")
}

func (f *triggerFixture) Record(context.Context, kernel.AccountID, policyapi.InternalError) error {
	f.evidenceWrites++
	return f.fail("target failure record")
}

func TestUnitAReleaseIsNotSettledByAnOwnersRefusal(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		phase string
		want  error
	}{
		{"unbound releases", kernel.ErrUnavailable},
		{"release read", errOwner},
		{"evaluation unavailable", errOwner},
		{"wrong evaluation type", evidence.ErrReceipt},
		{"queued counts", errOwner},
		{"policy stack snapshot", errOwner},
		{"input projection", errOwner},
		{"policy identities", errOwner},
		{"child creation", errOwner},
		{"target failure record", errOwner},
	} {
		t.Run(test.phase, func(t *testing.T) {
			t.Parallel()
			f := newReleaseFixture(t, test.phase)
			if err := f.service.Handle(t.Context(), f.job); !errors.Is(err, test.want) || f.commits != 0 {
				t.Errorf("Handle = %v with %d commits, want %v and none", err, f.commits, test.want)
			}
		})
	}
}

func TestUnitAReleaseWithNothingToTriggerIsSettled(t *testing.T) {
	t.Parallel()
	for _, phase := range []string{"deleted version", "no policies", "unbound evaluator", "no target"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			f := newReleaseFixture(t, phase)
			if err := f.service.Handle(t.Context(), f.job); err != nil {
				t.Fatal(err)
			}
			if f.commits != 1 || len(f.created) != 0 || f.evidenceWrites != 0 {
				t.Errorf("%d commits, %d runs and %d failures, want 1, 0 and 0", f.commits, len(f.created), f.evidenceWrites)
			}
		})
	}
}
