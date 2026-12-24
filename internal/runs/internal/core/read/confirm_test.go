package read_test

import (
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// TestUnitConfirmBlocker answers why a run cannot be confirmed: the state
// it is in, a plan it lost, an approval it waits for, or the caller's lack
// of the action, in that order.
func TestUnitConfirmBlocker(t *testing.T) {
	waiting := lifecycle.Run{Type: kernel.RunTypeTracked, State: kernel.RunStateUnconfirmed}
	holds := []accessapi.Action{accessapi.ActionRunConfirm}
	for name, c := range map[string]struct {
		run                    lifecycle.Run
		expired, needsApproval bool
		held                   []accessapi.Action
		want                   string
	}{
		"a run waiting for confirmation": {run: waiting, held: holds},
		"a destroy run waiting for it": {
			run: lifecycle.Run{Type: kernel.RunTypeDestroy, State: kernel.RunStateUnconfirmed}, held: holds,
		},
		"a planning run": {
			run: lifecycle.Run{Type: kernel.RunTypeTracked, State: kernel.RunStatePlanning}, held: holds,
			want: "this run is not confirmable",
		},
		"a finished run": {
			run:  lifecycle.Run{Type: kernel.RunTypeTracked, State: kernel.RunStateFinished},
			want: "this run is not confirmable",
		},
		"a run whose plan expired": {
			run: waiting, expired: true, needsApproval: true, held: holds,
			want: "a confirm needs the plan the run saved, which has expired",
		},
		"a run its policies have not approved": {
			run: waiting, needsApproval: true,
			want: "confirmation needs approval from every applicable policy",
		},
		"a caller without the action": {
			run: waiting, want: "You may not perform RUN_CONFIRM here.",
		},
	} {
		if got := read.ConfirmBlocker(c.run, c.expired, c.needsApproval, c.held); got != c.want {
			t.Errorf("ConfirmBlocker of %s = %q, want %q", name, got, c.want)
		}
	}
}

// TestUnitDeletesStack answers whether a run's end deletes its stack: a
// destroy run a deletion created, whatever its end, and any unended
// destroy run of a stack being deleted, but no other run of one.
func TestUnitDeletesStack(t *testing.T) {
	deleting := stacksapi.Settings{Deleting: true}
	destroy := func(state kernel.RunState, deletes bool) lifecycle.Run {
		return lifecycle.Run{Type: kernel.RunTypeDestroy, State: state, DeletesStack: deletes}
	}
	for name, c := range map[string]struct {
		run  lifecycle.Run
		st   stacksapi.Settings
		want bool
	}{
		"a deletion's destroy run":                 {destroy(kernel.RunStateQueued, true), deleting, true},
		"a deletion's failed destroy run":          {destroy(kernel.RunStateFailed, true), stacksapi.Settings{}, true},
		"a triggered destroy run":                  {destroy(kernel.RunStatePlanning, false), stacksapi.Settings{}, false},
		"a triggered one as the stack is deleted":  {destroy(kernel.RunStatePlanning, false), deleting, true},
		"one that ended before the stack's delete": {destroy(kernel.RunStateFinished, false), deleting, false},
		"a tracked run as the stack is deleted": {
			lifecycle.Run{Type: kernel.RunTypeTracked, State: kernel.RunStatePlanning}, deleting, false,
		},
	} {
		if got := read.DeletesStack(c.run, c.st); got != c.want {
			t.Errorf("DeletesStack of %s = %v, want %v", name, got, c.want)
		}
	}
}

// TestUnitDetailedResources answers which runs' resource changes are
// served: those of a Terraform or OpenTofu stack, not of a Terragrunt
// stack, whose runs record none, nor of a module.
func TestUnitDetailedResources(t *testing.T) {
	for _, c := range []struct {
		vendor string
		module *runsapi.Module
		want   bool
	}{
		{"terraform", nil, true},
		{"opentofu", nil, true},
		{"terragrunt", nil, false},
		{"", &runsapi.Module{}, false},
	} {
		if got := read.DetailedResources(lifecycle.Run{Module: c.module}, stacksapi.Settings{Vendor: c.vendor}); got != c.want {
			t.Errorf("DetailedResources of a %q run = %v, want %v", c.vendor, got, c.want)
		}
	}
}
