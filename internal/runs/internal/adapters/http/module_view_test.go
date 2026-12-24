package http

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/external"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/read"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// noTx is a transaction that commits and rolls back nothing, over a store
// that keeps its runs in memory.
type noTx struct{ pgx.Tx }

func (noTx) Commit(context.Context) error   { return nil }
func (noTx) Rollback(context.Context) error { return nil }

type memoryDB struct{}

func (memoryDB) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return noTx{}, nil }

// memoryRuns is the read store over runs by ID, each with no
// transitions, comments, external dependencies or stack run lock.
type memoryRuns struct {
	read.Store
	runs map[kernel.ULID]lifecycle.Run
}

func (m memoryRuns) Get(_ context.Context, _ kernel.AccountID, id kernel.ULID) (lifecycle.Run, error) {
	r, ok := m.runs[id]
	if !ok {
		return lifecycle.Run{}, read.ErrNotFound
	}
	return r, nil
}

func (memoryRuns) Histories(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]lifecycle.Step, error) {
	return map[kernel.ULID][]lifecycle.Step{}, nil
}

func (memoryRuns) Comments(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]read.Comment, error) {
	return map[kernel.ULID][]read.Comment{}, nil
}

func (memoryRuns) ExternalDependencies(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]external.Dependency, error) {
	return map[kernel.ULID][]external.Dependency{}, nil
}

func (memoryRuns) Places(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]read.Place, error) {
	return map[kernel.ULID]read.Place{}, nil
}

func (memoryRuns) Blockers(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]stacksapi.Blocker, error) {
	return map[kernel.ULID]stacksapi.Blocker{}, nil
}

// oneStack is the stacks domain holding the stack network alone.
type oneStack struct {
	stacksapi.Stacks
	network stacksapi.Settings
}

func (o oneStack) Settings(_ context.Context, _ kernel.AccountID, id kernel.ULID) (stacksapi.Settings, error) {
	if id != o.network.ID {
		return stacksapi.Settings{}, stacksapi.ErrNotFound
	}
	return o.network, nil
}

// readsAll is the access domain granting every caller SPACE_READ on
// every space.
type readsAll struct{ accessapi.Authorizer }

func (readsAll) Actions(context.Context, kernel.Principal, kernel.ULID) ([]accessapi.Action, error) {
	return []accessapi.Action{accessapi.ActionSpaceRead}, nil
}

// TestUnitModuleRunView renders a module's runs as the served Run: a test
// run under the title it was created with, or its commit's message when
// it has none, and a task under its commit's message, each with the
// module's slug in stackId; a stack's run keeps its commit's message, and
// a run of another module or one that does not exist is not found.
//
// ref: report 15 § 5.1
func TestUnitModuleRunView(t *testing.T) {
	space := kernel.NewULID()
	vpc := &runsapi.Module{ID: kernel.NewULID(), Slug: "terraform-aws-vpc", Name: "terraform-aws-vpc", Space: space}
	elsewhere := &runsapi.Module{ID: kernel.NewULID(), Slug: "terraform-aws-eks", Space: space}
	network := stacksapi.Settings{Stack: stacksapi.Stack{ID: kernel.NewULID(), Slug: "network", Space: space}}
	at := time.Unix(1_800_000_000, 0)
	run := func(m *runsapi.Module, typ kernel.RunType, title string) lifecycle.Run {
		r := lifecycle.Run{
			ID: kernel.NewULID(), Type: typ, State: kernel.RunStateQueued, Module: m, Title: title,
			Commit: stacksapi.Commit{Hash: "abc123", Message: "bump"}, CreatedAt: at, UpdatedAt: at,
		}
		if m == nil {
			r.Stack = network.ID
		}
		return r
	}
	named := run(vpc, kernel.RunTypeTesting, "default")
	expected := true
	named.ExpectFailure = &expected
	untitled := run(vpc, kernel.RunTypeTesting, "")
	task := run(vpc, kernel.RunTypeTask, "")
	theirs := run(elsewhere, kernel.RunTypeTesting, "default")
	stackRun := run(nil, kernel.RunTypeTracked, "")
	runs := map[kernel.ULID]lifecycle.Run{}
	for _, r := range []lifecycle.Run{named, untitled, task, theirs, stackRun} {
		runs[r.ID] = r
	}
	reader := read.New(read.Deps{
		DB: memoryDB{}, Store: memoryRuns{runs: runs}, Stacks: oneStack{network: network}, Authz: readsAll{},
	})
	views := NewModuleRunViews(reader)
	p := kernel.Principal{AccountID: kernel.NewAccountID()}

	docs, err := views.Views(t.Context(), p, vpc.ID, []kernel.ULID{named.ID, untitled.ID, task.ID})
	if err != nil || len(docs) != 3 {
		t.Fatalf("Views = %d documents, %v", len(docs), err)
	}
	for i, want := range []struct {
		title string
		typ   api.RunType
	}{{"default", api.RunTypeTESTING}, {"bump", api.RunTypeTESTING}, {"bump", api.RunTypeTASK}} {
		var got api.Run
		if err := json.Unmarshal(docs[i], &got); err != nil {
			t.Fatalf("document %d is no Run: %v", i, err)
		}
		if got.ExpectFailure != nil != (i == 0) {
			t.Errorf("document %d expects failure %v, want it set only on the negative test case", i, got.ExpectFailure)
		}
		if got.Title != want.title || got.StackId != "terraform-aws-vpc" || got.Type != want.typ ||
			got.State != api.RunStateQUEUED {
			t.Errorf("document %d = title %q, stackId %q, type %s, state %s; want %q, %q, %s, QUEUED",
				i, got.Title, got.StackId, got.Type, got.State, want.title, "terraform-aws-vpc", want.typ)
		}
	}
	if v, err := reader.One(t.Context(), p, stackRun); err != nil || runOf(v).Title != "bump" ||
		runOf(v).StackId != "network" {
		t.Errorf("a stack's run = %+v, %v; want title bump on network", runOf(v), err)
	}
	for name, id := range map[string]kernel.ULID{"another module's": theirs.ID, "an unknown": kernel.NewULID()} {
		if _, err := views.Views(t.Context(), p, vpc.ID, []kernel.ULID{named.ID, id}); !errors.Is(err, runsapi.ErrModuleRunNotFound) {
			t.Errorf("Views of %s run = %v, want ErrModuleRunNotFound", name, err)
		}
	}
}
