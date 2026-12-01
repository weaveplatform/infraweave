package http

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/external"
)

// TestUnitExternalDependencyMark answers a mark with no principal 401,
// and refuses a status the operation does not take before any read.
func TestUnitExternalDependencyMark(t *testing.T) {
	s := New(nil, nil, nil, nil, nil).WithExternal(external.New(external.Deps{}))
	_, err := s.RunExternalDependencyMarkAsCompleted(context.Background(),
		api.RunExternalDependencyMarkAsCompletedRequestObject{DependencyId: "ci"})
	if p, ok := errors.AsType[*problem.Error](err); !ok || p.Problem.Status != 401 {
		t.Errorf("no principal = %v", err)
	}
	ctx := kernel.WithPrincipal(context.Background(), kernel.Principal{
		Kind: kernel.PrincipalUser, AccountID: kernel.NewAccountID(), Login: "alice",
	})
	_, err = s.RunExternalDependencyMarkAsCompleted(ctx, api.RunExternalDependencyMarkAsCompletedRequestObject{
		DependencyId: "ci", Body: &api.RunExternalDependencyMarkAsCompletedRequest{Status: "DONE"},
	})
	if _, ok := errors.AsType[*kernel.Invalid](err); !ok {
		t.Errorf("unknown status = %v", err)
	}
	_, err = s.RunExternalDependencyMarkAsCompleted(ctx, api.RunExternalDependencyMarkAsCompletedRequestObject{DependencyId: "ci"})
	if _, ok := errors.AsType[*kernel.Invalid](err); !ok {
		t.Errorf("no body = %v", err)
	}
}

// TestUnitExternalOf answers each dependency with its status, its
// creation and its completion in Unix seconds, without a completion while
// it is PENDING.
func TestUnitExternalOf(t *testing.T) {
	at := time.Unix(1_700_000_000, 0)
	done := at.Add(time.Minute)
	got := externalOf([]external.Dependency{
		{ID: "a", Status: external.Pending, CreatedAt: at},
		{ID: "b", Status: external.Finished, CreatedAt: at, CompletedAt: &done},
	})
	if len(got) != 2 || got[0].CompletedAt != nil || got[0].CreatedAt != 1_700_000_000 ||
		got[1].CompletedAt == nil || *got[1].CompletedAt != 1_700_000_060 ||
		got[1].Status != api.RunExternalDependencyStatusFINISHED {
		t.Errorf("externalOf = %+v", got)
	}
	if got := externalOf(nil); got == nil || len(got) != 0 {
		t.Errorf("externalOf(nil) = %#v, want an empty list", got)
	}
}
