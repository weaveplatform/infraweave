package report

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"sync"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/iac"
	"github.com/weaveplatform/infraweave/internal/iac/plan"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/blobs"
	"github.com/weaveplatform/infraweave/internal/platform/seal"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/evidence"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/lifecycle"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/machine"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/policyinput"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// Chunk is a log chunk as the store indexes it: the state version and
// state it was written in, its sequence number there, its object's key
// and size, and when its first and last lines were written. A Lost chunk
// is one the worker gave up uploading, with no key and no bytes.
type Chunk struct {
	Version int64
	State   kernel.RunState
	Seq     int64
	Key     string
	Bytes   int64
	FirstAt time.Time
	LastAt  time.Time
	Lost    bool
}

// Artifact is an uploaded object other than a log chunk as the store
// records it: the state version it was uploaded in, its kind and name,
// and its object's key, size and SHA-256 as uploaded.
type Artifact struct {
	Version int64
	Kind    workersapi.UploadKind
	Name    string
	Key     string
	Size    int64
	SHA256  [32]byte
}

// Object is a stored object a purge deletes.
type Object struct {
	Store objectstore.Name
	Key   string
}

// Store is what reports need of the runs' storage. Each method joins the
// transaction its context carries.
type Store interface {
	// ReportOwner locates immutable ownership without taking the run lock.
	ReportOwner(context.Context, kernel.ULID) (Owner, error)
	// Handed reads the run id of whichever account has it and locks its
	// row; lifecycle.ErrNotFound when none has it.
	Handed(ctx context.Context, id kernel.ULID) (lifecycle.Run, error)
	// StateAt reads the state acct's run entered at state version
	// version.
	StateAt(ctx context.Context, acct kernel.AccountID, run kernel.ULID, version int64) (kernel.RunState, error)
	// ApprovalAt reads the committed gate evaluated after a planning report.
	ApprovalAt(context.Context, kernel.AccountID, kernel.ULID, int64) (evidence.Approval, bool, error)
	// ArtifactKey is run's artifact key, made the first time it is asked
	// for.
	ArtifactKey(ctx context.Context, run lifecycle.Run) (crypt.Value, error)
	// Indexed reports whether run's log chunk seq of state version
	// version is indexed.
	Indexed(ctx context.Context, run lifecycle.Run, version, seq int64) (bool, error)
	// IndexChunk indexes c, a log chunk of run.
	IndexChunk(ctx context.Context, run lifecycle.Run, c Chunk) error
	// NextChunk is the sequence number after the last chunk of run's log
	// of state version version, whether its worker indexed or counted it.
	NextChunk(ctx context.Context, run lifecycle.Run, version int64) (int64, error)
	// CountChunks records n as how many chunks run's worker cut its log
	// of state version version into.
	CountChunks(ctx context.Context, run lifecycle.Run, version, n int64) error
	// Recorded reports whether run recorded the object of kind named
	// name in state version version.
	Recorded(ctx context.Context, run lifecycle.Run, version int64, kind workersapi.UploadKind, name string) (bool, error)
	// Record records a, an uploaded object of run.
	Record(ctx context.Context, run lifecycle.Run, a Artifact) error
	// SetDelta keeps d, run's plan's delta, on the run.
	SetDelta(ctx context.Context, run lifecycle.Run, d kernel.PlanDelta) error
	// Workspace reads the key of the workspace run recorded last, and
	// false when it recorded none.
	Workspace(ctx context.Context, run lifecycle.Run) (string, bool, error)
	// Planned reads the key of the artifact name run recorded last while
	// planning, and false when it recorded none.
	Planned(ctx context.Context, run lifecycle.Run, name string) (string, bool, error)
	// ReplaceOutputs replaces the outputs of run's stack with outs.
	ReplaceOutputs(ctx context.Context, run lifecycle.Run, outs map[string]plan.Output) error
	// ReplaceDrift makes addresses the resources of run's stack that are
	// marked drifted, as run found them at at, each one already marked
	// keeping its first time, and names run the stack's detecting run;
	// no addresses clear the stack's marks and its detecting run.
	ReplaceDrift(ctx context.Context, run lifecycle.Run, addresses []string, at time.Time) error
	// PurgeObjects deletes up to batch of acct's log chunks or other
	// recorded objects and answers their objects, with the compacted log
	// of each state whose chunks it deleted; none once both are empty.
	PurgeObjects(ctx context.Context, acct kernel.AccountID, batch int) ([]Object, error)
}

// Objects records, signs and opens objects in blob_objects; blobs.Objects
// is one.
type Objects interface {
	Open(ctx context.Context, store objectstore.Name, key string) (io.ReadCloser, error)
	Begin(ctx context.Context, store objectstore.Name, key string, size int64, sum []byte) error
	BeginSealed(ctx context.Context, store objectstore.Name, key string, size int64, sum, content []byte) error
	SignPut(ctx context.Context, store objectstore.Name, key string, size int64, sum []byte) (objectstore.Signed, error)
	SignGet(ctx context.Context, store objectstore.Name, key string) (objectstore.Signed, error)
	Put(ctx context.Context, store objectstore.Name, key string, r io.Reader, size int64) (objectstore.Object, error)
	Commit(ctx context.Context, store objectstore.Name, key string) error
	CommitUpload(ctx context.Context, store objectstore.Name, key string) (objectstore.Object, error)
	Delete(ctx context.Context, store objectstore.Name, key string) error
}

// Mover moves a run; the lifecycle is one.
type Mover interface {
	Transition(ctx context.Context, req lifecycle.Request) (lifecycle.Run, error)
}

// Stacks reads a run's stack for the plan decision; stacksapi.Stacks is
// one.
type Stacks interface {
	Get(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Stack, error)
	LockForRun(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Settings, error)
	Settings(ctx context.Context, acct kernel.AccountID, id kernel.ULID) (stacksapi.Settings, error)
}

// Owner is the immutable account and stack needed before taking a run lock,
// or the module a module's run belongs to, whose Stack is zero.
type Owner struct {
	Account kernel.AccountID
	Stack   kernel.ULID
	Module  *runsapi.Module
}

// Deps are what reports read and write through: the database a purge
// opens its transactions on, the runs' storage, the objects, the
// lifecycle, and the stacks the plan decision reads.
type Deps struct {
	Policies       policyapi.Evaluator
	Selection      policyapi.Selection
	Inputs         policyapi.RunInputBuilder
	PolicyStore    policyinput.Store
	PolicyStacks   stacksapi.PolicySnapshots
	PolicyMetadata policyinput.Metadata
	Now            func() time.Time
	DB             tx.Beginner
	Store          Store
	Objects        Objects
	Lifecycle      Mover
	Stacks         Stacks
	Spaces         accessapi.Spaces
	// Events is the outbox a drift detection run that finds drift appends
	// its drift_detected event to.
	Events lifecycle.Events
}

// Service is the runs domain's workersapi.Reports.
//
// ref: decision 0008 § "Phases, reports and the plan decision"
// ref: decision 0008 § "Logs and artifacts"
type Service struct {
	d     Deps
	mu    sync.RWMutex
	hooks []runsapi.DriftHook
	// modules hears the registry modules each stack's run resolved; nil
	// until BindModules binds it.
	modules runsapi.RunModules
}

var _ workersapi.Reports = (*Service)(nil)

// New returns the service over d.
func New(d Deps) *Service {
	if d.Now == nil {
		d.Now = time.Now
	}
	return &Service{d: d}
}

// BindDriftHooks makes hooks what each drift detection run's finish
// calls, in its transaction. It runs during construction, before the
// service takes a report.
func (s *Service) BindDriftHooks(hooks ...runsapi.DriftHook) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hooks = append(s.hooks, hooks...)
}

// BindModules makes m what hears the registry modules each stack's run
// resolved. It runs during construction, before the service takes a
// report.
func (s *Service) BindModules(m runsapi.RunModules) { s.modules = m }

// The largest object of each kind a worker may declare, as uploaded: a
// log chunk the runner cuts at 1 MiB, an artifact as large as a plan's
// JSON grows, a workspace large enough for providers and modules, and
// observability artifacts, which are traces and metrics. The API
// document's size bound is the largest of them.
//
// ref: decision 0008 § "Logs and artifacts"
var maxSize = map[workersapi.UploadKind]int64{
	workersapi.UploadLogChunk:      1 << 20,
	workersapi.UploadArtifact:      512 << 20,
	workersapi.UploadWorkspace:     2 << 30,
	workersapi.UploadObservability: 64 << 20,
}

// storeOf is each upload kind's store.
var storeOf = map[workersapi.UploadKind]objectstore.Name{
	workersapi.UploadLogChunk:      objectstore.RunLogs,
	workersapi.UploadArtifact:      objectstore.RunArtifacts,
	workersapi.UploadWorkspace:     objectstore.Workspaces,
	workersapi.UploadObservability: objectstore.RunObservability,
}

// name is an upload's name: one key segment, never . or .., so a key
// stays under its run's prefix.
var name = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// seqName is a log chunk's name: its sequence number in decimal, as
// strconv.FormatInt writes it, so one sequence number has one key.
var seqName = regexp.MustCompile(`^(0|[1-9][0-9]{0,17})$`)

// held reads run id, as a run token names it, and locks its row; the run
// must be on a private pool's worker.
func (s *Service) held(ctx context.Context, id kernel.ULID) (lifecycle.Run, error) {
	if !tx.In(ctx) {
		return lifecycle.Run{}, lifecycle.ErrNoTransaction
	}
	r, err := s.d.Store.Handed(ctx, id)
	switch {
	case errors.Is(err, lifecycle.ErrNotFound):
		return r, fmt.Errorf("%w: %s", workersapi.ErrNotOnWorker, id)
	case err != nil:
		return r, err //nolint:wrapcheck // the store names the read
	case r.ExecutionPool() == nil || !r.State.OnWorker():
		return r, fmt.Errorf("%w: run %s is %s", workersapi.ErrNotOnWorker, id, r.State)
	}
	return r, nil
}

// current is held, at state version version.
func (s *Service) current(ctx context.Context, id kernel.ULID, version int64) (lifecycle.Run, error) {
	r, err := s.held(ctx, id)
	if err == nil && r.Version != version {
		err = fmt.Errorf("%w: run %s is at %d, not %d", workersapi.ErrMovedOn, id, r.Version,
			version)
	}
	return r, err
}

// Report moves run id as r reports, as workersapi.Reports says, through
// the edges a worker's report drives, and answers the next step; a
// succeeded report of PLANNING takes the plan decision instead. A report
// one state version behind is answered as it was when it took the run's
// last transition, so a worker whose answer was lost asks again.
func (s *Service) Report(ctx context.Context, id kernel.ULID, r workersapi.Report) (workersapi.Step, error) {
	if planned(r) != (r.Delta != nil) {
		return workersapi.Step{}, fmt.Errorf("%w: %s %s", workersapi.ErrDeltaRefused, r.State,
			r.Event)
	}
	if r.Modules != nil && !initialized(r) {
		return workersapi.Step{}, fmt.Errorf("%w: %s %s", workersapi.ErrModulesRefused, r.State,
			r.Event)
	}
	if err := s.fence(ctx, id); err != nil {
		return workersapi.Step{}, err
	}
	run, err := s.held(ctx, id)
	if err != nil && (!errors.Is(err, workersapi.ErrNotOnWorker) || run.ExecutionPool() == nil) {
		return workersapi.Step{}, err
	}
	switch r.StateVersion {
	case run.Version:
		if err != nil {
			return workersapi.Step{}, err
		}
		return s.reportCurrent(ctx, run, r)
	case run.Version - 1:
		if err != nil && !planned(r) {
			return workersapi.Step{}, err
		}
		from, readErr := s.d.Store.StateAt(ctx, run.Account, run.ID, r.StateVersion)
		if readErr != nil {
			return workersapi.Step{}, readErr //nolint:wrapcheck // the store names the read
		}
		if planned(r) && from == kernel.RunStatePlanning && decided(run.Type, run.State) {
			committed, readErr := s.committedPlan(ctx, run)
			if readErr != nil {
				return workersapi.Step{}, readErr
			}
			if committed && (run.Delta == nil || *run.Delta != *r.Delta) {
				return workersapi.Step{}, fmt.Errorf("%w: planning replay delta differs", workersapi.ErrMovedOn)
			}
			if committed || err == nil {
				return step(run), nil
			}
		}
		if err != nil {
			return workersapi.Step{}, err
		}
		if to, err := target(run, from, r); err == nil && to == run.State && to != from {
			return step(run), nil
		}
	case run.Version - 2:
		replay, err := s.approvalReplay(ctx, run, r)
		if err != nil {
			return workersapi.Step{}, err
		}
		if replay {
			return step(run), nil
		}
	}
	return workersapi.Step{}, fmt.Errorf("%w: run %s is at %d, not %d", workersapi.ErrMovedOn,
		id, run.Version, r.StateVersion)
}

// reportCurrent applies a report only to the phase version the worker holds.
func (s *Service) reportCurrent(ctx context.Context, run lifecycle.Run, r workersapi.Report) (workersapi.Step, error) {
	if r.LogChunks != nil && r.Event != workersapi.ReportStarted && r.State == run.State {
		if err := s.d.Store.CountChunks(ctx, run, run.Version, *r.LogChunks); err != nil {
			return workersapi.Step{}, err //nolint:wrapcheck // the store names the write
		}
	}
	if planned(r) && run.State == kernel.RunStatePlanning {
		return s.decide(ctx, run, r)
	}
	to, err := target(run, run.State, r)
	if err != nil {
		return workersapi.Step{}, err
	}
	if to == run.State {
		return step(run), nil
	}
	if applied(run, r) {
		if err := s.settle(ctx, run); err != nil {
			return workersapi.Step{}, err
		}
	}
	if r.Modules != nil {
		if err := s.resolved(ctx, run, r.Modules); err != nil {
			return workersapi.Step{}, err
		}
	}
	var metadata json.RawMessage
	if parsed(run, r) {
		if metadata, err = s.moduleMetadata(ctx, run); err != nil {
			return workersapi.Step{}, err
		}
	}
	if destroyed(run, r) {
		// The stack's resources are gone, and its outputs and drift marks
		// with them.
		if err := s.d.Store.ReplaceOutputs(ctx, run, map[string]plan.Output{}); err != nil {
			return workersapi.Step{}, err //nolint:wrapcheck // the store names the write
		}
		if err := s.undrifted(ctx, run); err != nil {
			return workersapi.Step{}, err
		}
	}
	actor, note, failedIn := lifecycle.Actor{}, r.Details, kernel.RunState("")
	switch {
	case to == kernel.RunStateStopped:
		actor, note = run.Stop.Ends(note)
	case r.Event == workersapi.ReportFailed && cleansUp(run.Type, run.State, to):
		note, failedIn = cleanUpNote, run.State
	}
	skipped := r.SkipDestroying && run.Type == kernel.RunTypeTesting &&
		run.State == kernel.RunStateApplying && to == kernel.RunStateDestroying
	if skipped {
		note = skippedNote
	}
	return s.move(ctx, run, lifecycle.Request{
		To: to, Driver: machine.DriverWorkerReport, Actor: actor, Note: note, FailedIn: failedIn,
		Destroyed: run.Type == kernel.RunTypeTesting && run.State == kernel.RunStateDestroying &&
			r.Event == workersapi.ReportSucceeded && !run.DestroySkipped,
		DestroySkipped: skipped, Metadata: metadata,
	})
}

// settle records, in the report's transaction, what the apply that
// finishes run left: its stack's outputs and no drift.
func (s *Service) settle(ctx context.Context, run lifecycle.Run) error {
	if err := s.keepOutputs(ctx, run); err != nil {
		return err
	}
	return s.undrifted(ctx, run)
}

// resolved hands modules, what run's initialization resolved, to the
// domain that owns modules, in the report's transaction. A stack uses what
// its tracked runs resolve: a proposed run tries a commit the stack may
// never take, and leaves what it uses alone.
//
// ref: capture C380
func (s *Service) resolved(ctx context.Context, run lifecycle.Run, modules []workersapi.ResolvedModule) error {
	if s.modules == nil || run.Type != kernel.RunTypeTracked {
		return nil
	}
	out := make([]runsapi.ResolvedModule, len(modules))
	for i, m := range modules {
		out[i] = runsapi.ResolvedModule{Source: m.Source, Version: m.Version}
	}
	return s.modules.Resolved(ctx, run.Account, run.Stack, run.ID, out) //nolint:wrapcheck // the registry names the write
}

// moduleMetadata is the module metadata document run, a PARSE run in
// PERFORMING, recorded at its state version; ErrNoModuleMetadata when it
// recorded none, or one the server cannot read.
func (s *Service) moduleMetadata(ctx context.Context, run lifecycle.Run) (json.RawMessage, error) {
	ok, err := s.d.Store.Recorded(ctx, run, run.Version, workersapi.UploadArtifact, ModuleMetadataDocument)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	if !ok {
		return nil, fmt.Errorf("%w: run %s", workersapi.ErrNoModuleMetadata, run.ID)
	}
	var doc []byte
	if err := s.read(ctx, key(run, ModuleMetadataDocument), func(r io.Reader) (err error) {
		doc, err = io.ReadAll(r)
		return err //nolint:wrapcheck // the object names the read
	}); err != nil {
		return nil, fmt.Errorf("%w: run %s: %w", workersapi.ErrNoModuleMetadata, run.ID, err)
	}
	if !json.Valid(doc) {
		return nil, fmt.Errorf("%w: run %s: the document is not JSON", workersapi.ErrNoModuleMetadata, run.ID)
	}
	return doc, nil
}

// skippedNote is the note of a test case's move into a DESTROYING that
// destroys nothing, its environment setting INFRAWEAVE_SKIP_DESTROYING, as
// Spacelift writes it under its own variable's name.
const skippedNote = "INFRAWEAVE_SKIP_DESTROYING set, step skipped"

// approvalReplay recognizes only the two committed transitions produced by a
// planning report followed immediately by its approval gate. It never evaluates
// again and does not accept a changed delta or a later human transition.
func (s *Service) approvalReplay(ctx context.Context, run lifecycle.Run, r workersapi.Report) (bool, error) {
	if !planned(r) || r.State != kernel.RunStatePlanning || run.Delta == nil || *run.Delta != *r.Delta {
		return false, nil
	}
	from, err := s.d.Store.StateAt(ctx, run.Account, run.ID, r.StateVersion)
	if err != nil {
		return false, fmt.Errorf("runs: read report replay state: %w", err)
	}
	if from != kernel.RunStatePlanning {
		return false, nil
	}
	gate, found, err := s.d.Store.ApprovalAt(ctx, run.Account, run.ID, r.StateVersion+1)
	if err != nil {
		return false, fmt.Errorf("runs: read report replay approval: %w", err)
	}
	if !found || !decided(run.Type, gate.State) {
		return false, nil
	}
	to := kernel.RunState("")
	if gate.HasPolicies && gate.Outcome == policyapi.Reject {
		to = kernel.RunStateFailed
	}
	if gate.State == kernel.RunStatePendingReview && (!gate.HasPolicies && gate.Outcome == policyapi.NoPolicies || gate.Outcome == policyapi.Approve) {
		to = kernel.RunStateFinished
	}
	edge, ok := machine.Allowed(run.Type, gate.State, to, machine.DriverApproval)
	return ok && edge.To == run.State, nil
}

// move moves run as req asks, from the state version run is at, and
// answers the next step.
func (s *Service) move(ctx context.Context, run lifecycle.Run, req lifecycle.Request) (workersapi.Step, error) {
	req.Account, req.Run, req.Version = run.Account, run.ID, run.Version
	moved, err := s.d.Lifecycle.Transition(ctx, req)
	if err != nil {
		return workersapi.Step{}, err //nolint:wrapcheck // the lifecycle names the move
	}
	return step(moved), nil
}

// decide takes the plan decision for run, in PLANNING, on r's delta, in
// the report's transaction: it keeps the delta on the run and moves it
// to the state Decision answers for its stack.
//
// ref: decision 0008 § "Phases, reports and the plan decision"
func (s *Service) decide(ctx context.Context, run lifecycle.Run, r workersapi.Report) (workersapi.Step, error) {
	st, err := s.decisionStack(ctx, run)
	if err != nil {
		return workersapi.Step{}, err
	}
	if err := s.d.Store.SetDelta(ctx, run, *r.Delta); err != nil {
		return workersapi.Step{}, err //nolint:wrapcheck // the store names the write
	}
	result, err := s.evaluatePlan(ctx, run)
	if err != nil {
		return workersapi.Step{}, err
	}
	to, note, err := s.planTarget(ctx, run, *r.Delta, st, r.Details, result)
	if err != nil {
		return workersapi.Step{}, err
	}
	if err := s.logPlanPolicies(ctx, run, result); err != nil {
		return workersapi.Step{}, err
	}
	moved, err := s.d.Lifecycle.Transition(ctx, lifecycle.Request{
		Account: run.Account, Run: run.ID, Version: run.Version, To: to, Driver: machine.DriverDecision,
		Note: note, Receipts: result.Receipts,
	})
	if err != nil {
		return workersapi.Step{}, fmt.Errorf("runs: commit plan decision: %w", err)
	}
	if run.DriftDetection && moved.State == kernel.RunStateFinished {
		if err := s.driftFinished(ctx, run); err != nil {
			return workersapi.Step{}, err
		}
	}
	if run.Type == kernel.RunTypeTracked && moved.State == kernel.RunStateFinished {
		// A tracked run whose plan changes nothing finishes here, with
		// its stack matching its code.
		if err := s.undrifted(ctx, run); err != nil {
			return workersapi.Step{}, err
		}
	}
	return step(moved), nil
}

// decisionStack is the stack the plan decision of run reads: none for a
// module's run, whose decision its type alone takes.
func (s *Service) decisionStack(ctx context.Context, run lifecycle.Run) (stacksapi.Settings, error) {
	if run.Module != nil {
		return stacksapi.Settings{}, nil
	}
	return s.d.Stacks.Settings(ctx, run.Account, run.Stack) //nolint:wrapcheck // the stacks domain names the read
}

// Decision is the state the plan decision moves a run of type t out of
// PLANNING to when no plan policy is attached, from its plan's delta d and
// its stack st: a test case applies (T21); a destroy run destroys (T47),
// whatever its plan and its stack's autodeploy, as its trigger asked; a
// tracked run with changes applies when its stack deploys automatically
// and is unlocked (T21), and waits for confirmation otherwise (T20); any
// other run, or a tracked one whose plan changes nothing, finishes (T17).
// A type with none of these edges is refused by the lifecycle.
//
// ref: decision 0008 § "Phases, reports and the plan decision"
// ref: decision 0008 § "The destroy trigger"
func Decision(t kernel.RunType, d kernel.PlanDelta, st stacksapi.Settings) kernel.RunState {
	switch {
	case t == kernel.RunTypeTesting:
		return kernel.RunStateApplying
	case t == kernel.RunTypeDestroy:
		return kernel.RunStateDestroying
	case t != kernel.RunTypeTracked || !d.Changes():
		return kernel.RunStateFinished
	case st.Autodeploy && st.Lock == nil:
		return kernel.RunStateApplying
	default:
		return kernel.RunStateUnconfirmed
	}
}

// The documents a run records that the server reads: the plan's JSON
// and any custom plan policy inputs while planning, the outputs' JSON while applying, and a PARSE run's
// module metadata while performing.
const (
	PlanDocument           = "plan.json"
	OutputsDocument        = "outputs.json"
	ModuleMetadataDocument = "module-metadata.json"
	CustomInputsDocument   = "custom-inputs.json"
)

// initialized reports whether r is a succeeded report of INITIALIZING.
func initialized(r workersapi.Report) bool {
	return r.State == kernel.RunStateInitializing && r.Event == workersapi.ReportSucceeded
}

// applied reports whether r is a succeeded report of a tracked run's
// APPLYING, whose outputs become its stack's.
func applied(run lifecycle.Run, r workersapi.Report) bool {
	return run.Type == kernel.RunTypeTracked && run.State == kernel.RunStateApplying &&
		r.State == kernel.RunStateApplying && r.Event == workersapi.ReportSucceeded
}

// parsed reports whether r is a succeeded report of a PARSE run's
// PERFORMING, which its runner reports after it records the module's
// metadata.
func parsed(run lifecycle.Run, r workersapi.Report) bool {
	return run.Type == kernel.RunTypeParse && run.State == kernel.RunStatePerforming &&
		r.State == kernel.RunStatePerforming && r.Event == workersapi.ReportSucceeded
}

// destroyed reports whether r is a succeeded report of a destroy run's
// DESTROYING, after which its stack has no outputs.
func destroyed(run lifecycle.Run, r workersapi.Report) bool {
	return run.Type == kernel.RunTypeDestroy && run.State == kernel.RunStateDestroying &&
		r.State == kernel.RunStateDestroying && r.Event == workersapi.ReportSucceeded
}

// keepOutputs replaces the outputs of run's stack, in the report's
// transaction, with those its apply recorded at its state version, each
// with its description from the plan's JSON the run recorded while
// planning, or none once the store's retention removed it. A sensitive
// output keeps a value only while the stack's
// EnableSensitiveOutputUpload allows it: the runner drops one its
// launcher or its specification's stack does not allow, and this drops
// one a runner kept against the stack's setting, or kept before the
// setting was turned off. A run that recorded no outputs the server
// reads is ErrNoOutputs, since its runner records them before its
// report, unless its stack is a Terragrunt stack: its runner records
// none, as its specification marks it, and its stack then has none, as
// any outputs an earlier run kept no longer describe what it applied.
//
// ref: decision 0008 § "Logs and artifacts"
// ref: decision 0008 § "Phases, reports and the plan decision"
func (s *Service) keepOutputs(ctx context.Context, run lifecycle.Run) error {
	ok, err := s.d.Store.Recorded(ctx, run, run.Version, workersapi.UploadArtifact,
		OutputsDocument)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	if !ok {
		st, err := s.d.Stacks.Settings(ctx, run.Account, run.Stack)
		if err != nil {
			return err //nolint:wrapcheck // the stacks domain names the read
		}
		if st.Vendor == string(iac.Terragrunt) {
			//nolint:wrapcheck // the store names the write
			return s.d.Store.ReplaceOutputs(ctx, run, map[string]plan.Output{})
		}
		return fmt.Errorf("%w: run %s", workersapi.ErrNoOutputs, run.ID)
	}
	var outs map[string]plan.Output
	if err := s.read(ctx, key(run, OutputsDocument), func(r io.Reader) (err error) {
		outs, err = plan.ReadOutputs(r)
		return err //nolint:wrapcheck // plan names the document
	}); err != nil {
		return fmt.Errorf("%w: run %s: %w", workersapi.ErrNoOutputs, run.ID, err)
	}
	st, err := s.d.Stacks.Settings(ctx, run.Account, run.Stack)
	if err != nil {
		return err //nolint:wrapcheck // the stacks domain names the read
	}
	for name, o := range outs {
		if o.Sensitive && !st.EnableSensitiveOutputUpload {
			o.Value = nil
			outs[name] = o
		}
	}
	planned, ok, err := s.d.Store.Planned(ctx, run, PlanDocument)
	if err != nil {
		return err //nolint:wrapcheck // the store names the read
	}
	var descriptions map[string]string
	if ok {
		err := s.read(ctx, planned, func(r io.Reader) (err error) {
			descriptions, err = plan.Descriptions(r)
			return err //nolint:wrapcheck // plan names the document
		})
		if err != nil && !errors.Is(err, objectstore.ErrNotFound) {
			return fmt.Errorf("runs: read run %s's plan for its outputs: %w", run.ID, err)
		}
	}
	for name, d := range descriptions {
		if o, ok := outs[name]; ok {
			o.Description = d
			outs[name] = o
		}
	}
	return s.d.Store.ReplaceOutputs(ctx, run, outs) //nolint:wrapcheck // the store names the write
}

// read opens the run artifact at key and reads it with f.
func (s *Service) read(ctx context.Context, key string, f func(io.Reader) error) error {
	r, err := s.d.Objects.Open(ctx, objectstore.RunArtifacts, key)
	if err != nil {
		return err //nolint:wrapcheck // blobs names the object
	}
	defer r.Close()
	return f(r)
}

// planned reports whether r is a succeeded report of PLANNING, the one
// that carries the plan's delta.
func planned(r workersapi.Report) bool {
	return r.Event == workersapi.ReportSucceeded && r.State == kernel.RunStatePlanning
}

// decided reports whether the plan decision moves a run of type t out of
// PLANNING to state, so a repeated planning report finds its decision
// whatever the stack is now.
func decided(t kernel.RunType, state kernel.RunState) bool {
	return slices.ContainsFunc(machine.Next(t, kernel.RunStatePlanning), func(e machine.Edge) bool {
		return e.To == state && slices.Contains(e.Drivers, machine.DriverDecision)
	})
}

// target is the state run, in state from, enters on r: for a
// started report of the state from leads to, its handover's edge; for a
// started report of from itself, from; for a succeeded, failed or stopped
// report of from, the edge a worker's report drives out of from to the
// next phase, to FAILED or to STOPPED. A succeeded report of PLANNING has
// no such edge: Report takes the plan decision for it. A succeeded report
// of a test case's DESTROYING after an earlier phase failed takes T41:
// the run fails, as any failed phase fails it; one whose destroy its
// environment skips takes T40 whatever failed before.
//
// ref: report 15 § 5.1
func target(run lifecycle.Run, from kernel.RunState, r workersapi.Report) (kernel.RunState, error) {
	t := run.Type
	failedBefore := t == kernel.RunTypeTesting && from == kernel.RunStateDestroying &&
		run.FailedIn != "" && !run.DestroySkipped
	if r.Event == workersapi.ReportStarted && r.State == from && !preparing(from) {
		return from, nil
	}
	for _, e := range machine.Next(t, from) {
		if !slices.Contains(e.Drivers, machine.DriverWorkerReport) {
			continue
		}
		var ok bool
		switch r.Event {
		case workersapi.ReportStarted:
			ok = preparing(from) && e.To == r.State
		case workersapi.ReportSucceeded:
			ok = r.State == from && !preparing(from) && e.To != kernel.RunStateStopped &&
				(e.To == kernel.RunStateFailed) == failedBefore
		case workersapi.ReportFailed:
			ok = r.State == from && (e.To == kernel.RunStateFailed || cleansUp(t, from, e.To))
		case workersapi.ReportStopped:
			ok = r.State == from && e.To == kernel.RunStateStopped
		}
		if ok {
			return e.To, nil
		}
	}
	return "", fmt.Errorf("%w: %s %s while %s", workersapi.ErrReportRefused, r.State, r.Event,
		from)
}

// cleansUp reports whether a failed report moves a run of type t from
// from to to to destroy what it applied: a test case's failed apply
// takes T39, since a partial apply may have created resources.
//
// ref: report 15 § 5.1
func cleansUp(t kernel.RunType, from, to kernel.RunState) bool {
	return t == kernel.RunTypeTesting && from == kernel.RunStateApplying &&
		to == kernel.RunStateDestroying
}

// cleanUpNote is the note of a test case's move into DESTROYING after its
// apply failed, as Spacelift writes it.
const cleanUpNote = "Applying failed, but cleaning up created resources if any"

// preparing reports whether a worker prepares a run in s, before its
// first started report.
func preparing(s kernel.RunState) bool {
	return s == kernel.RunStatePreparing || s == kernel.RunStatePreparingApply ||
		s == kernel.RunStatePreparingReplan
}

// step is what a worker does with run as it is: exit once it ended, pause
// while it waits for a decision, and execute its state otherwise.
func step(run lifecycle.Run) workersapi.Step {
	out := workersapi.Step{
		Action: workersapi.ActionExecute, State: run.State, StateVersion: run.Version,
	}
	switch {
	case run.State.Terminal():
		out.Action = workersapi.ActionExit
	case run.State == kernel.RunStateUnconfirmed || run.State == kernel.RunStatePendingReview:
		out.Action = workersapi.ActionPause
	}
	return out
}

// key is the key of run's object named name in its current state, as the
// runner builds it from the run's specification.
func key(run lifecycle.Run, name string) string {
	return kernel.RunObjectKey(run.Account, run.ID, run.State, run.Version, name)
}

// LogKey is the key, in the run-logs store, of the object acct's run's
// log of state at state version version is compacted into: its chunks'
// prefix ending in .log.
//
// ref: decision 0008 § "Logs and artifacts"
func LogKey(acct kernel.AccountID, run kernel.ULID, state kernel.RunState, version int64) string {
	return fmt.Sprintf("%s/%s/%s-%d.log", acct, run, state, version)
}

// Uploads records and signs each of ups, as workersapi.Reports says,
// after checking every declaration: its kind, its name, a log chunk's
// being a sequence number, its size within its kind's limit, and a
// 32-byte SHA-256. An artifact's row holds the content key the runner
// seals it under, derived from the run's artifact key and its key, so
// the server opens it later.
func (s *Service) Uploads(ctx context.Context, id kernel.ULID, version int64, ups []workersapi.Upload) ([]workersapi.SignedUpload, error) {
	run, err := s.current(ctx, id, version)
	if err != nil {
		return nil, err
	}
	if err := checkUploads(ups); err != nil {
		return nil, err
	}
	for i, u := range ups {
		if err := planReceipt(run, u.Kind, u.Name, u.PlanSanitization, fmt.Sprintf("/uploads/%d/planSanitization", i)); err != nil {
			return nil, err
		}
	}
	var (
		artifact crypt.Value
		opened   bool
	)
	out := make([]workersapi.SignedUpload, 0, len(ups))
	for _, u := range ups {
		store, k := storeOf[u.Kind], key(run, u.Name)
		if u.Kind == workersapi.UploadArtifact {
			if !opened {
				if artifact, err = s.d.Store.ArtifactKey(ctx, run); err != nil {
					return nil, err //nolint:wrapcheck // the store names the key
				}
				opened = true
			}
			var content []byte
			if content, err = seal.ArtifactKey(artifact.Reveal(), k); err != nil {
				return nil, err //nolint:wrapcheck // the seal package names the key
			}
			err = s.d.Objects.BeginSealed(ctx, store, k, u.Size, u.SHA256, content)
		} else {
			err = s.d.Objects.Begin(ctx, store, k, u.Size, u.SHA256)
		}
		if errors.Is(err, blobs.ErrKeyInUse) {
			return nil, fmt.Errorf("%w: %s %s", workersapi.ErrUploadExists, u.Kind, u.Name)
		}
		if err != nil {
			return nil, err //nolint:wrapcheck // blobs names the object
		}
		signed, err := s.d.Objects.SignPut(ctx, store, k, u.Size, u.SHA256)
		if err != nil {
			return nil, err //nolint:wrapcheck // the drivers name the object
		}
		header := make(map[string]string, len(signed.Header))
		for _, h := range slices.Sorted(maps.Keys(signed.Header)) {
			header[h] = signed.Header.Get(h)
		}
		out = append(out, workersapi.SignedUpload{
			Kind: u.Kind, Name: u.Name, Key: k, URL: signed.URL, Header: header,
		})
	}
	return out, nil
}

// checkUploads refuses, in one *kernel.Invalid, every declaration of ups
// that names no kind, a name a key cannot hold, a log chunk's name that
// is not its sequence number, a size outside its kind's limit or a
// SHA-256 of other than 32 bytes, as the worker API's schema does.
func checkUploads(ups []workersapi.Upload) error {
	var errs []kernel.FieldError
	refuse := func(i int, field, reason, msg string) {
		errs = append(errs, kernel.FieldError{
			Pointer: fmt.Sprintf("/uploads/%d/%s", i, field), Reason: reason, Message: msg,
		})
	}
	for i, u := range ups {
		limit, ok := maxSize[u.Kind]
		switch {
		case !ok:
			refuse(i, "kind", kernel.ReasonEnum, "The kind is not an upload kind.")
		case u.Kind == workersapi.UploadLogChunk && !seqName.MatchString(u.Name):
			refuse(i, "name", kernel.ReasonPattern,
				"A log chunk's name is its sequence number in decimal.")
		case !name.MatchString(u.Name):
			refuse(i, "name", kernel.ReasonPattern, "The name is not one key segment.")
		}
		if u.Size < 0 || (ok && u.Size > limit) {
			refuse(i, "size", kernel.ReasonMaximum,
				fmt.Sprintf("The size exceeds the %d bytes of the kind.", limit))
		}
		if len(u.SHA256) != 32 {
			refuse(i, "sha256", kernel.ReasonFormat, "The SHA-256 is not 32 bytes.")
		}
	}
	if errs == nil {
		return nil
	}
	return &kernel.Invalid{Detail: "The uploads are refused.", Errors: errs}
}

// uploadInvalid is a commit's refusal of the upload at pointer, whose
// object is missing or does not match its declaration, as a
// *kernel.Invalid; any other error is returned as it is.
func uploadInvalid(err error, pointer string) error {
	if errors.Is(err, blobs.ErrNotUploaded) || errors.Is(err, objectstore.ErrSize) ||
		errors.Is(err, blobs.ErrChecksum) {
		return &kernel.Invalid{
			Detail: "An upload is missing or does not match its declaration.",
			Errors: []kernel.FieldError{{
				Pointer: pointer, Reason: kernel.ReasonRule, Message: err.Error(),
			}},
		}
	}
	return err
}

// LogChunks commits and indexes each of chunks, as workersapi.Reports
// says, in the run's current state; a lost chunk is indexed with no
// object.
func (s *Service) LogChunks(ctx context.Context, id kernel.ULID, version int64, chunks []workersapi.LogChunk) error {
	run, err := s.current(ctx, id, version)
	if err != nil {
		return err
	}
	for i, c := range chunks {
		if c.Seq < 0 || c.LastAt.Before(c.FirstAt) {
			return &kernel.Invalid{
				Detail: "The log chunks are refused.",
				Errors: []kernel.FieldError{{
					Pointer: fmt.Sprintf("/chunks/%d", i), Reason: kernel.ReasonRule,
					Message: "A chunk's sequence number is at least 0 and its last line is not " +
						"before its first.",
				}},
			}
		}
		done, err := s.d.Store.Indexed(ctx, run, version, c.Seq)
		if err != nil || done {
			if err != nil {
				return err //nolint:wrapcheck // the store names the read
			}
			continue
		}
		ch := Chunk{
			Version: version, State: run.State, Seq: c.Seq, FirstAt: c.FirstAt, LastAt: c.LastAt,
			Lost: c.Lost,
		}
		if !c.Lost {
			ch.Key = key(run, strconv.FormatInt(c.Seq, 10))
			obj, err := s.d.Objects.CommitUpload(ctx, objectstore.RunLogs, ch.Key)
			if err != nil {
				return uploadInvalid(err, fmt.Sprintf("/chunks/%d", i))
			}
			ch.Bytes = obj.Size
		}
		if err := s.d.Store.IndexChunk(ctx, run, ch); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
	}
	return nil
}

// Artifacts commits and records each of recs, as workersapi.Reports says,
// in the run's current state.
func (s *Service) Artifacts(ctx context.Context, id kernel.ULID, version int64, recs []workersapi.Recorded) error {
	run, err := s.current(ctx, id, version)
	if err != nil {
		return err
	}
	for i, r := range recs {
		if err := planReceipt(run, r.Kind, r.Name, r.PlanSanitization, fmt.Sprintf("/artifacts/%d/planSanitization", i)); err != nil {
			return err
		}
	}
	for i, r := range recs {
		store, ok := storeOf[r.Kind]
		if !ok || r.Kind == workersapi.UploadLogChunk || !name.MatchString(r.Name) {
			return &kernel.Invalid{
				Detail: "The artifacts are refused.",
				Errors: []kernel.FieldError{
					{
						Pointer: fmt.Sprintf("/artifacts/%d", i),
						Reason:  kernel.ReasonRule,
						Message: "An artifact is an artifact, workspace or observability upload with a " +
							"name of one key segment.",
					},
				},
			}
		}
		done, err := s.d.Store.Recorded(ctx, run, version, r.Kind, r.Name)
		if err != nil || done {
			if err != nil {
				return err //nolint:wrapcheck // the store names the read
			}
			continue
		}
		k := key(run, r.Name)
		obj, err := s.d.Objects.CommitUpload(ctx, store, k)
		if err != nil {
			return uploadInvalid(err, fmt.Sprintf("/artifacts/%d", i))
		}
		if err := s.d.Store.Record(ctx, run, Artifact{
			Version: version, Kind: r.Kind, Name: r.Name, Key: k, Size: obj.Size,
			SHA256: obj.SHA256,
		}); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
	}
	return nil
}

// Workspace signs a GET URL of the workspace run id recorded last, as
// workersapi.Reports says.
func (s *Service) Workspace(ctx context.Context, id kernel.ULID) (string, error) {
	run, err := s.held(ctx, id)
	if err != nil {
		return "", err
	}
	k, ok, err := s.d.Store.Workspace(ctx, run)
	if err != nil {
		return "", err //nolint:wrapcheck // the store names the read
	}
	if !ok {
		return "", fmt.Errorf("%w: %s", workersapi.ErrNoWorkspace, id)
	}
	signed, err := s.d.Objects.SignGet(ctx, objectstore.Workspaces, k)
	if errors.Is(err, objectstore.ErrNotFound) {
		return "", fmt.Errorf("%w: run %s's workspace expired", workersapi.ErrNoWorkspace, id)
	}
	if err != nil {
		return "", err //nolint:wrapcheck // blobs names the object
	}
	return signed.URL, nil
}

// PurgeObjects deletes up to batch of the deleted account acct's log
// chunks, or else of its other recorded objects, with their objects, in
// one transaction, and reports whether none was left.
func (s *Service) PurgeObjects(ctx context.Context, acct kernel.AccountID, batch int) (bool, error) {
	var done bool
	err := tx.Do(ctx, s.d.DB, tx.Options{}, func(ctx context.Context) error {
		objs, err := s.d.Store.PurgeObjects(ctx, acct, batch)
		if err != nil {
			return err //nolint:wrapcheck // the store names the purge
		}
		done = len(objs) == 0
		for _, o := range objs {
			if err := s.d.Objects.Delete(ctx, o.Store, o.Key); err != nil {
				return err //nolint:wrapcheck // blobs names the object
			}
		}
		return nil
	})
	return done, err //nolint:wrapcheck // named above
}

// planReceipt fences old in-flight runners as well as new registrations. An old
// signed PUT is not enough to index a raw plan after the server is upgraded.
func planReceipt(run lifecycle.Run, kind workersapi.UploadKind, name string, mode workersapi.SanitizationMode, pointer string) error {
	if kind != workersapi.UploadArtifact || name != "plan.json" {
		if mode == "" {
			return nil
		}
	} else {
		expected := workersapi.SanitizationDefault
		if run.ResolvedConfig != nil && run.ResolvedConfig.Execution.PlanSanitization != "" {
			expected = run.ResolvedConfig.Execution.PlanSanitization
		}
		if (mode == workersapi.SanitizationDefault || mode == workersapi.SanitizationSmart || mode == workersapi.SanitizationNone) && mode == expected {
			return nil
		}
	}
	return &kernel.Invalid{
		Detail: "The plan sanitization receipt is refused.",
		Errors: []kernel.FieldError{
			{Pointer: pointer, Reason: kernel.ReasonRule, Message: "plan.json requires its resolved sanitization mode; upgrade the launcher and retry the run."},
		},
	}
}
