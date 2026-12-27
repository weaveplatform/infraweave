package assembly

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"slices"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// memObjects keeps the objects a worker uploads in memory: put stands
// for the worker's PUT to a signed URL, and the reads blobs answers are
// those of the bytes put.
type memObjects struct {
	Objects

	mu   sync.Mutex
	data map[string][]byte
}

func (o *memObjects) put(key string, b []byte) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.data[key] = bytes.Clone(b)
}

func (*memObjects) Begin(context.Context, objectstore.Name, string, int64, []byte) error { return nil }

func (*memObjects) BeginSealed(context.Context, objectstore.Name, string, int64, []byte, []byte) error {
	return nil
}

func (*memObjects) SignPut(_ context.Context, _ objectstore.Name, key string, _ int64, _ []byte) (objectstore.Signed, error) {
	return objectstore.Signed{URL: "https://objects.test/" + key}, nil
}

func (o *memObjects) Put(_ context.Context, _ objectstore.Name, key string, r io.Reader, _ int64) (objectstore.Object, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return objectstore.Object{}, err
	}
	o.put(key, b)
	return objectstore.Object{Size: int64(len(b)), SHA256: sha256.Sum256(b)}, nil
}

func (*memObjects) Commit(context.Context, objectstore.Name, string) error { return nil }

var errNoObject = errors.New("no such object")

func (o *memObjects) CommitUpload(_ context.Context, _ objectstore.Name, key string) (objectstore.Object, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	b, ok := o.data[key]
	if !ok {
		return objectstore.Object{}, errNoObject
	}
	return objectstore.Object{Size: int64(len(b)), SHA256: sha256.Sum256(b)}, nil
}

func (o *memObjects) Open(_ context.Context, _ objectstore.Name, key string) (io.ReadCloser, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	b, ok := o.data[key]
	if !ok {
		return nil, errNoObject
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

// parseRuns is testRuns whose domain keeps its workers' uploads in
// memory.
func parseRuns(t *testing.T) (*testRuns, *memObjects) {
	t.Helper()
	w := newTestRuns(t)
	objects := &memObjects{data: map[string][]byte{}}
	w.domain = New(Deps{
		DB: w.db, Keys: w.keys, Spaces: heldSpaces{}, ClaimSpaces: heldSpaces{}, ClaimStacks: noStacks{},
		Events: w.updates, Jobs: w.jobs, Now: w.clock, Settings: DefaultSettings(), Objects: objects,
	})
	w.module.RunnerImage = "registry.example/runner:1"
	return w, objects
}

// createParse creates a PARSE run of w's module.
func (w *testRuns) createParse(t *testing.T) kernel.ULID {
	t.Helper()
	var made runsapi.CreatedRun
	if err := w.in(t, func(ctx context.Context) error {
		var err error
		made, err = w.domain.Creator().Create(ctx, runsapi.CreateRequest{
			Account: w.acct, Type: kernel.RunTypeParse, TriggeredBy: "alice", Mode: runsapi.None,
			Commit: runsapi.Commit{
				Hash: "4f1c2d3", Branch: "main", Message: "Add the subnet module", AuthorName: "Alice",
				Timestamp: w.clock(),
			},
			Module: &w.module,
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return made.ID
}

// performing creates a PARSE run, has a worker claim it and reports it
// started PERFORMING, which ends the handover.
func (w *testRuns) performing(t *testing.T) (kernel.ULID, kernel.ULID, workersapi.Step) {
	t.Helper()
	run := w.createParse(t)
	w.walk(t)
	worker := kernel.NewULID()
	a := w.claim(t, worker)
	if a.Run != run || a.State != kernel.RunStatePreparing {
		t.Fatalf("the claim took %+v, want %s PREPARING", a, run)
	}
	s := w.mustReport(t, run, workersapi.Report{
		StateVersion: a.StateVersion, State: kernel.RunStatePerforming, Event: workersapi.ReportStarted,
	})
	if s.State != kernel.RunStatePerforming {
		t.Fatalf("the started report answered %+v, want PERFORMING", s)
	}
	return run, worker, s
}

// moduleMetadata is the name of the artifact a PARSE run records its
// module's metadata in.
const moduleMetadata = "module-metadata.json"

// recordMetadata uploads doc as run's module metadata at s and records it.
func (w *testRuns) recordMetadata(t *testing.T, objects *memObjects, run kernel.ULID, s workersapi.Step, doc []byte) {
	t.Helper()
	sum := sha256.Sum256(doc)
	if err := w.in(t, func(ctx context.Context) error {
		signed, err := w.domain.Reports().Uploads(ctx, run, s.StateVersion, []workersapi.Upload{{
			Kind: workersapi.UploadArtifact, Name: moduleMetadata, Size: int64(len(doc)), SHA256: sum[:],
		}})
		if err != nil {
			return err
		}
		objects.put(signed[0].Key, doc)
		return w.domain.Reports().Artifacts(ctx, run, s.StateVersion, []workersapi.Recorded{{
			Kind: workersapi.UploadArtifact, Name: moduleMetadata,
		}})
	}); err != nil {
		t.Fatal(err)
	}
}

// TestAccAParseRunPerformsAndFinishes takes a PARSE run from its claim
// straight to PERFORMING and to FINISHED once its metadata is recorded;
// a failed report fails one, and a PARSE run never initializes.
//
// ref: capture C360
func TestAccAParseRunPerformsAndFinishes(t *testing.T) {
	w, objects := parseRuns(t)
	run, _, s := w.performing(t)
	succeeded := workersapi.Report{
		StateVersion: s.StateVersion, State: kernel.RunStatePerforming, Event: workersapi.ReportSucceeded,
	}
	if _, err := w.report(t, run, succeeded); !errors.Is(err, workersapi.ErrNoModuleMetadata) {
		t.Errorf("a succeeded report with no metadata recorded: %v, want ErrNoModuleMetadata", err)
	}
	if h := w.history(t, run, s.StateVersion); h[len(h)-1] != kernel.RunStatePerforming {
		t.Errorf("the run is %v after the refused report, want PERFORMING", h)
	}
	w.recordMetadata(t, objects, run, s, []byte(`{"root":{}}`))
	end := w.mustReport(t, run, succeeded)
	if end.State != kernel.RunStateFinished {
		t.Errorf("the succeeded report answered %+v, want FINISHED", end)
	}
	want := []kernel.RunState{
		kernel.RunStateQueued, kernel.RunStateReady, kernel.RunStatePreparing, kernel.RunStatePerforming,
		kernel.RunStateFinished,
	}
	if h := w.history(t, run, end.StateVersion); !slices.Equal(h, want) {
		t.Errorf("the history is %v, want %v", h, want)
	}

	second, _, s2 := w.performing(t)
	failed := w.mustReport(t, second, workersapi.Report{
		StateVersion: s2.StateVersion, State: kernel.RunStatePerforming, Event: workersapi.ReportFailed,
	})
	if failed.State != kernel.RunStateFailed {
		t.Errorf("the failed report answered %+v, want FAILED", failed)
	}

	third := w.createParse(t)
	w.walk(t)
	a := w.claim(t, kernel.NewULID())
	if a.Run != third {
		t.Fatalf("the claim took %s, want %s", a.Run, third)
	}
	if _, err := w.report(t, third, workersapi.Report{
		StateVersion: a.StateVersion, State: kernel.RunStateInitializing, Event: workersapi.ReportStarted,
	}); err == nil {
		t.Error("a PARSE run started INITIALIZING")
	}
}

// parseHook records each PARSE run's end it hears, in the ending's
// transaction, refusing each ending with err while it is set.
type parseHook struct {
	mu    sync.Mutex
	ended []runsapi.ParseEnded
	err   error
}

func (h *parseHook) Ended(ctx context.Context, e runsapi.ParseEnded) error {
	if !tx.In(ctx) {
		return runsapi.ErrNoTransaction
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.err != nil {
		return h.err
	}
	h.ended = append(h.ended, e)
	return nil
}

func (h *parseHook) of(run kernel.ULID) []runsapi.ParseEnded {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []runsapi.ParseEnded
	for _, e := range h.ended {
		if e.Run == run {
			out = append(out, e)
		}
	}
	return out
}

func (h *parseHook) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.ended)
}

// TestAccAModulesParseHookHearsTheMetadata ends a module's PARSE run in
// each way one can end and checks that the module's owner hears each
// ending once, with the metadata the run recorded when it finished; a
// test run calls no parse hook and a PARSE run no test hook, and a
// refused ending leaves the run where it was.
//
// ref: capture C360
func TestAccAModulesParseHookHearsTheMetadata(t *testing.T) {
	w, objects := parseRuns(t)
	hook, tests := &parseHook{}, &testHook{}
	w.domain.BindParseHooks(hook)
	w.domain.BindTestHooks(tests)
	doc := []byte(`{"root": {"inputs": [{"name": "cidr", "required": true}]}}`)

	for _, c := range []struct {
		name     string
		end      func(t *testing.T) kernel.ULID
		state    kernel.RunState
		metadata []byte
	}{
		{"finished", func(t *testing.T) kernel.ULID {
			run, _, s := w.performing(t)
			w.recordMetadata(t, objects, run, s, doc)
			w.ends(t, run, s, workersapi.ReportSucceeded)
			return run
		}, kernel.RunStateFinished, doc},
		{"failed by its worker", func(t *testing.T) kernel.ULID {
			run, _, s := w.performing(t)
			w.ends(t, run, s, workersapi.ReportFailed)
			return run
		}, kernel.RunStateFailed, nil},
		{"canceled while QUEUED", func(t *testing.T) kernel.ULID {
			run := w.createParse(t)
			w.expire(t)
			return run
		}, kernel.RunStateCanceled, nil},
		{"its worker lost in PERFORMING", func(t *testing.T) kernel.ULID {
			run, worker, _ := w.performing(t)
			w.lose(t, worker)
			return run
		}, kernel.RunStateFailed, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			run := c.end(t)
			got := hook.of(run)
			if len(got) != 1 || got[0].Account != w.acct || got[0].Module != w.module.ID ||
				got[0].State != c.state || !bytes.Equal(got[0].Metadata, c.metadata) {
				t.Errorf("the hook heard %+v, want once %s with metadata %s", got, c.state, c.metadata)
			}
			if n := tests.count(); n != 0 {
				t.Errorf("the test hook heard %d endings of PARSE runs", n)
			}
		})
	}

	t.Run("a test run", func(t *testing.T) {
		before := hook.count()
		run, _, s := w.initializing(t)
		w.ends(t, run, s, workersapi.ReportFailed)
		if n := hook.count(); n != before {
			t.Errorf("the parse hook heard %d endings of a test run", n-before)
		}
	})

	t.Run("a refused ending", func(t *testing.T) {
		run, _, s := w.performing(t)
		w.recordMetadata(t, objects, run, s, doc)
		refused := errors.New("the registry refuses")
		hook.mu.Lock()
		hook.err = refused
		hook.mu.Unlock()
		_, err := w.report(t, run, workersapi.Report{
			StateVersion: s.StateVersion, State: kernel.RunStatePerforming, Event: workersapi.ReportSucceeded,
		})
		hook.mu.Lock()
		hook.err = nil
		hook.mu.Unlock()
		if !errors.Is(err, refused) {
			t.Errorf("Report = %v, want the hook's error", err)
		}
		if _, err := w.domain.HistoryAt(t.Context(), w.acct, run,
			s.StateVersion+1); !errors.Is(err, runsapi.ErrHistoryNotFound) {
			t.Errorf("HistoryAt the refused ending = %v, want ErrHistoryNotFound", err)
		}
	})
}
