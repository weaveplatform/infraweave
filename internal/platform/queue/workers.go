package queue

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/sql/notify"
)

// Handler runs one claimed job. It must tolerate running twice: delivery
// is at least once. A handler whose effect is database writes makes them
// in a transaction that ends with CompleteTx; ctx ends at the kind's
// timeout, on shutdown after the grace, or when the lease is lost.
type Handler func(ctx context.Context, j Job) error

// Handler timeouts. MaxTimeout is Spacelift's 900-second processing bound.
//
// ref: decision 0011
const (
	DefaultTimeout = 5 * time.Minute
	MaxTimeout     = 15 * time.Minute
)

// HandlerOptions are a kind's settings that only the replica running it
// needs.
type HandlerOptions struct {
	// Timeout bounds one attempt; 0 means DefaultTimeout.
	Timeout time.Duration
	// Feature, when set, is the feature an account's entitlement must
	// include for its jobs to run.
	// ref: decision 0021
	Feature string
	// RetryDelay is the wait before the attempt after a failed one; nil
	// means Backoff.
	RetryDelay func(attempt int) time.Duration
}

// Registration is a kind's handler and its options, as a domain hands
// them to the process that registers them.
type Registration struct {
	Kind    Kind
	Handler Handler
	Options HandlerOptions
}

// ErrRegister reports a registration the process must not start with.
var ErrRegister = errors.New("invalid job registration")

type registered struct {
	kind    Kind
	handle  Handler
	timeout time.Duration
	feature string
	retry   func(attempt int) time.Duration
}

// Registry holds the handlers a process runs. It is filled before Run and
// read only after.
type Registry struct {
	kinds map[string]registered
}

// NewRegistry returns an empty Registry.
func NewRegistry() *Registry { return &Registry{kinds: map[string]registered{}} }

// Register runs h for jobs of kind k. An invalid kind, a nil handler, a
// kind registered twice or a timeout above MaxTimeout is an error, so the
// process does not start.
func (r *Registry) Register(k Kind, h Handler, o HandlerOptions) error {
	if err := k.validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrRegister, err)
	}
	if o.Timeout == 0 {
		o.Timeout = DefaultTimeout
	}
	switch {
	case h == nil:
		return fmt.Errorf("%w: %s has no handler", ErrRegister, k.Name)
	case o.Timeout < 0 || o.Timeout > MaxTimeout:
		return fmt.Errorf(
			"%w: %s's timeout %s is outside (0, %s]",
			ErrRegister,
			k.Name,
			o.Timeout,
			MaxTimeout,
		)
	}
	if _, ok := r.kinds[k.Name]; ok {
		return fmt.Errorf("%w: %s is registered twice", ErrRegister, k.Name)
	}
	if o.RetryDelay == nil {
		o.RetryDelay = Backoff
	}
	r.kinds[k.Name] = registered{
		kind:    k,
		handle:  h,
		timeout: o.Timeout,
		feature: o.Feature,
		retry:   o.RetryDelay,
	}
	return nil
}

// Missing are those of kinds that have no handler.
func (r *Registry) Missing(kinds []string) []string {
	var out []string
	for _, k := range kinds {
		if _, ok := r.kinds[k]; !ok {
			out = append(out, k)
		}
	}
	return out
}

// on is the registered kinds of queue n, the only ones its claims take: a
// job of a kind this replica does not know, as during a rolling upgrade,
// stays pending for one that does.
func (r *Registry) on(n Name) []string {
	var kinds []string
	for name, k := range r.kinds {
		if k.kind.Queue == n {
			kinds = append(kinds, name)
		}
	}
	slices.Sort(kinds)
	return kinds
}

type snoozed struct {
	d   time.Duration
	why error
}

func (s snoozed) Error() string { return fmt.Sprintf("snoozed for %s", s.d) }

// Snooze is a handler result that returns the job to pending for d without
// counting the attempt, for work that is not ready yet.
func Snooze(d time.Duration) error { return snoozed{d: d} }

// SnoozeFor is Snooze for the reason why, such as a provider's rate limit,
// which the worker logs: a job that waits has no other trace until it ends.
func SnoozeFor(d time.Duration, why error) error { return snoozed{d, why} }

type permanent struct{ err error }

func (p permanent) Error() string { return p.err.Error() }
func (p permanent) Unwrap() error { return p.err }

// Permanent is a handler result that makes the job dead at once, for a
// failure no retry can mend, such as a payload that does not decode.
func Permanent(err error) error { return permanent{err} }

// Ends reports whether j is over when its handler answers err: err is
// Permanent, or this was j's last attempt. A snoozed job goes on. A handler
// that must record its own failure asks this first.
func (j Job) Ends(err error) bool {
	if err == nil {
		return false
	}
	if _, ok := errors.AsType[snoozed](err); ok {
		return false
	}
	_, ok := errors.AsType[permanent](err)
	return ok || j.MaxAttempts > 0 && j.Attempt >= j.MaxAttempts
}

// Entitlements decides whether an account's entitlement includes a
// feature.
type Entitlements interface {
	Allowed(ctx context.Context, account kernel.ULID, feature string) (bool, error)
}

// AllowAll is the Entitlements of an installation without the feature
// catalogue: every feature is included.
type AllowAll struct{}

// Allowed implements Entitlements.
func (AllowAll) Allowed(context.Context, kernel.ULID, string) (bool, error) { return true, nil }

// Causes a handler's context ends with.
var (
	errTimeout  = errors.New("job timed out")
	errShutdown = errors.New("replica shutting down")
)

// errPanic marks a handler that panicked; the job is retried.
var errPanic = errors.New("handler panicked")

// settleTimeout bounds recording an attempt's outcome, which must happen
// even after the handler's context ended. It starts when the handler
// returns, so a handler that spends its whole timeout still has all of it:
// a deadline shared with the handler would leave a timed-out job running
// until its lease lapses instead of retrying on its backoff.
const settleTimeout = 30 * time.Second

// claimGrace bounds the claim a replica is making when it is told to stop. The
// claim can be committed already, and a caller that gives up on it at once
// never learns which jobs are its own: they stay running until their lease
// lapses.
const claimGrace = 5 * time.Second

// Workers runs the registered kinds' jobs: a pool per logical queue with
// that queue's worker count.
type Workers struct {
	q     *Queue
	reg   *Registry
	cfg   Config
	ent   Entitlements
	wake  <-chan notify.Message
	log   *slog.Logger
	owner string
	// settleTimeout is settleTimeout; tests shorten it.
	settleTimeout time.Duration
	// waiting, when set, is called each time a queue's pool waits; tests
	// use it to enqueue only once a pool is idle.
	waiting func(Name)
	// skipped counts the jobs completed unrun because their account lacks
	// the kind's feature, the infraweave.features.skipped metric.
	// ref: decision 0011
	skipped atomic.Int64
	// pools are nil until Run.
	pools atomic.Pointer[map[Name]*pool]
	// attempts, latency and duration are nil until Measure.
	attempts          metric.Int64Counter
	latency, duration metric.Float64Histogram
	// tracer is nil until Trace.
	tracer trace.Tracer
}

// NewWorkers runs reg's handlers on q's jobs as cfg says. wake delivers
// infraweave_jobs notifications, whose payload is a queue's name; owner
// names this replica on the jobs it claims.
func NewWorkers(q *Queue, reg *Registry, cfg Config, ent Entitlements, wake <-chan notify.Message, log *slog.Logger, owner string) *Workers {
	return &Workers{
		q: q, reg: reg, cfg: cfg, ent: ent, wake: wake, log: log, owner: owner,
		settleTimeout: settleTimeout,
	}
}

// Measure records on meter what the workers do: each attempt's outcome, how
// long a due job waited to be claimed, how long its handler ran, and the
// jobs skipped for their account's entitlement.
func (w *Workers) Measure(meter metric.Meter) error {
	attempts, attemptsErr := meter.Int64Counter("infraweave.queue.attempts",
		metric.WithDescription("Attempts at a job, by how they ended"), metric.WithUnit("{attempt}"))
	latency, latencyErr := meter.Float64Histogram("infraweave.queue.claim_latency",
		metric.WithDescription("Time a job was due before a worker claimed it"), metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(.01, .05, .1, .5, 1, 5, 15, 30, 60, 300, 900))
	duration, durationErr := meter.Float64Histogram("infraweave.queue.job.duration",
		metric.WithDescription("Time a job's handler ran, whatever its outcome"), metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(.01, .05, .1, .5, 1, 5, 15, 30, 60, 300, 900))
	_, skippedErr := meter.Int64ObservableCounter("infraweave.features.skipped",
		metric.WithDescription("Jobs completed unrun because their account lacks the feature"), metric.WithUnit("{job}"),
		metric.WithInt64Callback(func(_ context.Context, o metric.Int64Observer) error {
			o.Observe(w.skipped.Load())
			return nil
		}))
	if err := errors.Join(attemptsErr, latencyErr, durationErr, skippedErr); err != nil {
		return fmt.Errorf("queue: metrics: %w", err)
	}
	w.attempts, w.latency, w.duration = attempts, latency, duration
	return nil
}

// Trace gives each job the workers run a span from tracer, which its
// handler's context and its log lines carry.
func (w *Workers) Trace(tracer trace.Tracer) { w.tracer = tracer }

type pool struct {
	name  Name
	kinds []string
	slots chan struct{}
	wake  chan struct{}
	// polled is when the pool last learned which jobs are due, or had no slot
	// for one, in Unix nanoseconds.
	polled atomic.Int64
}

// ErrStalled reports a queue whose jobs the workers stopped claiming.
var ErrStalled = errors.New("the workers don't claim jobs")

// Claiming fails when a pool has not completed a poll within twice
// queue.poll_interval, as when its claim hangs or keeps failing. Workers that
// don't run yet have completed none.
//
// ref: decision 0017 § "Health"
func (w *Workers) Claiming() error {
	pools := w.pools.Load()
	if pools == nil {
		return fmt.Errorf("%w: they have not started", ErrStalled)
	}
	for _, n := range Queues {
		p, ok := (*pools)[n]
		if !ok {
			continue
		}
		if since := time.Since(time.Unix(0, p.polled.Load())); since > 2*w.cfg.PollInterval {
			return fmt.Errorf("%w: the queue %s was last read %s ago", ErrStalled, n, since.Round(time.Millisecond))
		}
	}
	return nil
}

// poke wakes the pool without blocking; one pending wake-up is enough.
func (p *pool) poke() {
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Run claims and runs jobs until ctx ends, then shuts down: it stops
// claiming, lets running handlers finish for queue.shutdown_grace, then
// cancels the rest and hands their jobs back without counting the attempt.
// It returns once every handler has.
func (w *Workers) Run(ctx context.Context) {
	base, stop := context.WithCancelCause(context.WithoutCancel(ctx))
	defer stop(nil)
	pools := map[Name]*pool{}
	var started []any
	for _, n := range Queues {
		kinds, workers := w.reg.on(n), w.cfg.Workers(n)
		if len(kinds) == 0 || workers == 0 {
			continue
		}
		pools[n] = &pool{
			name:  n,
			kinds: kinds,
			slots: make(chan struct{}, workers),
			wake:  make(chan struct{}, 1),
		}
		pools[n].polled.Store(time.Now().UnixNano())
		started = append(started, string(n), workers)
	}
	w.pools.Store(&pools)
	w.log.Info("queue workers started", slog.Group("workers", started...))
	var loops, running sync.WaitGroup
	for _, p := range pools {
		loops.Go(func() { w.poll(ctx, base, p, &running) })
	}
	loops.Go(func() { w.route(ctx, pools) })
	loops.Go(func() { w.recover(ctx) })
	loops.Wait()

	done := make(chan struct{})
	go func() {
		running.Wait()
		close(done)
	}()
	grace := time.NewTimer(w.cfg.ShutdownGrace)
	defer grace.Stop()
	select {
	case <-done:
	case <-grace.C:
		stop(errShutdown)
		<-done
	}
	w.log.Info("queue workers stopped")
}

// claim takes up to n of p's jobs. When ctx ends meanwhile, it waits up to
// claimGrace for the answer and hands the jobs back, so that a stopping replica
// starts none and keeps none.
func (w *Workers) claim(ctx context.Context, p *pool, n int) ([]Job, error) {
	asking, giveUp := context.WithCancel(context.WithoutCancel(ctx))
	defer giveUp()
	defer context.AfterFunc(ctx, func() {
		select {
		case <-asking.Done():
		case <-time.After(claimGrace):
			giveUp()
		}
	})()
	jobs, err := w.q.Claim(asking, p.name, p.kinds, n, w.cfg.Lease, w.owner)
	if err != nil || ctx.Err() == nil {
		return jobs, err
	}
	settle, cancel := w.settle(ctx)
	defer cancel()
	for _, j := range jobs {
		w.record(ctx, w.log.With("kind", j.Kind, "job", j.ID, "attempt", j.Attempt), j.Kind, "released", w.q.Release(settle, j))
	}
	return nil, nil
}

// poll claims as many jobs as p has free slots, then waits for a
// notification, a freed slot or the poll interval.
func (w *Workers) poll(ctx, base context.Context, p *pool, running *sync.WaitGroup) {
	timer := time.NewTimer(0)
	defer timer.Stop()
	failing := false
	for {
		if ctx.Err() != nil {
			return
		}
		var err error
		if free := cap(p.slots) - len(p.slots); free > 0 {
			var jobs []Job
			jobs, err = w.claim(ctx, p, free)
			switch {
			case err != nil && ctx.Err() == nil && !failing:
				failing = true
				w.log.Warn("queue claim failed", "queue", string(p.name), "error", err)
			case err == nil && failing:
				failing = false
				w.log.Info("queue claim recovered", "queue", string(p.name))
			}
			for _, j := range jobs {
				if w.latency != nil {
					w.latency.Record(ctx, max(0, j.Waited).Seconds(),
						metric.WithAttributes(attribute.String("queue", string(p.name))))
				}
				p.slots <- struct{}{}
				running.Go(func() {
					defer func() {
						<-p.slots
						p.poke()
					}()
					w.run(base, j)
				})
			}
		}
		if err == nil {
			p.polled.Store(time.Now().UnixNano())
		}
		if w.waiting != nil {
			w.waiting(p.name)
		}
		timer.Reset(w.cfg.PollInterval)
		select {
		case <-ctx.Done():
			return
		case <-p.wake:
		case <-timer.C:
		}
	}
}

// route wakes the pool a notification names, and every pool on a resync,
// since notifications sent while the listener was away are lost.
func (w *Workers) route(ctx context.Context, pools map[Name]*pool) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-w.wake:
			for n, p := range pools {
				if m.Resync || string(n) == m.Payload {
					p.poke()
				}
			}
		}
	}
}

// recover returns lapsed leases to pending every poll interval, so a
// crashed replica's work is taken over within one lease.
func (w *Workers) recover(ctx context.Context) {
	t := time.NewTicker(w.cfg.PollInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if n, err := w.q.Recover(ctx); err == nil && n > 0 {
				w.log.Warn("jobs recovered from lapsed leases", "jobs", n)
			}
		}
	}
}

// Skipped is infraweave.features.skipped: how many jobs these workers
// completed without running because their account's entitlement lacks
// their kind's feature.
func (w *Workers) Skipped() int64 { return w.skipped.Load() }

// run runs one claimed job and records its outcome.
func (w *Workers) run(base context.Context, j Job) {
	base, span := w.span(base, j)
	defer span.End()
	r := w.reg.kinds[j.Kind]
	log := w.log.With("kind", j.Kind, "job", j.ID, "attempt", j.Attempt)
	if w.withheld(base, log, r, j) {
		return
	}
	hctx, lose := context.WithCancelCause(base)
	defer lose(nil)
	hctx, stop := context.WithTimeoutCause(hctx, r.timeout, errTimeout)
	defer stop()
	kept := make(chan struct{})
	go w.keep(hctx, j, lose, kept)
	start := time.Now()
	err := call(hctx, log, r.handle, j)
	if w.duration != nil {
		w.duration.Record(base, time.Since(start).Seconds(), metric.WithAttributes(
			attribute.String("queue", string(r.kind.Queue)), attribute.String("kind", j.Kind)))
	}
	cause := context.Cause(hctx)
	stop()
	<-kept
	settle, cancel := w.settle(base)
	defer cancel()
	switch {
	case err == nil && j.completed():
		w.record(settle, log, j.Kind, "succeeded", nil)
	case errors.Is(cause, ErrLeaseLost):
		w.record(settle, log.With("error", err), j.Kind, "discarded", ErrLeaseLost)
	case err == nil:
		w.record(settle, log, j.Kind, "succeeded", w.q.Complete(settle, j))
	case errors.Is(context.Cause(base), errShutdown):
		w.record(settle, log, j.Kind, "released", w.q.Release(settle, j))
	default:
		var s snoozed
		var p permanent
		switch {
		case errors.As(err, &s):
			if s.why != nil {
				log.InfoContext(settle, "job waits", "for", s.d.String(), "error", s.why)
			}
			w.record(settle, log, j.Kind, "snoozed", w.q.Snooze(settle, j, s.d))
		case errors.As(err, &p):
			dead, kerr := w.q.kill(settle, j, p.err)
			w.failed(settle, log, j.Kind, "permanent failure", p.err, dead, kerr)
		default:
			if errors.Is(cause, errTimeout) {
				err = fmt.Errorf("%w after %s: %w", errTimeout, r.timeout, err)
			}
			w.fail(settle, log, r, j, err)
		}
	}
}

// withheld settles j without running it when its account's entitlement
// lacks its kind's feature, or fails it when the entitlement cannot be read.
func (w *Workers) withheld(base context.Context, log *slog.Logger, r registered, j Job) bool {
	if r.feature == "" || j.Account.IsZero() {
		return false
	}
	ok, err := w.ent.Allowed(base, j.Account, r.feature)
	settle, cancel := w.settle(base)
	defer cancel()
	switch {
	case err != nil:
		w.fail(settle, log, r, j, fmt.Errorf("check entitlement: %w", err))
	case !ok:
		w.skipped.Add(1)
		log.InfoContext(settle, "job skipped: feature outside the account's entitlement", "feature", r.feature)
		w.record(settle, log, j.Kind, "skipped", w.q.Complete(settle, j))
	default:
		return false
	}
	return true
}

// settle bounds recording an outcome with a settleTimeout of its own that
// outlives base, so a replica shutting down still records what it ran.
func (w *Workers) settle(base context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(base), w.settleTimeout)
}

// keep renews j's lease every third of it until ctx ends, and ends the
// handler's context with ErrLeaseLost when the lease was taken over.
func (w *Workers) keep(
	ctx context.Context,
	j Job,
	lose context.CancelCauseFunc,
	done chan<- struct{},
) {
	defer close(done)
	t := time.NewTicker(w.cfg.Lease / 3)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			err := w.q.Extend(ctx, j, w.cfg.Lease)
			if errors.Is(err, ErrLeaseLost) && !j.completed() {
				lose(ErrLeaseLost)
				return
			}
		}
	}
}

func (w *Workers) fail(ctx context.Context, log *slog.Logger, r registered, j Job, cause error) {
	dead, err := w.q.FailAfter(ctx, j, cause, r.retry(j.Attempt))
	w.failed(ctx, log, j.Kind, "attempts exhausted", cause, dead, err)
}

// failed logs a failed attempt whose outcome, recorded with err, is that
// its job is dead for reason, or runs again.
func (w *Workers) failed(ctx context.Context, log *slog.Logger, kind, reason string, cause error, dead bool, err error) {
	trace.SpanFromContext(ctx).SetStatus(codes.Error, cause.Error())
	if dead {
		log.WarnContext(ctx, "job dead: "+reason, "error", cause)
		w.record(ctx, log, kind, "dead", err)
		return
	}
	log.InfoContext(ctx, "job failed; retrying", "error", cause)
	w.record(ctx, log, kind, "retried", err)
}

// The outcomes of an attempt whose result the jobs table does not hold.
const (
	leaseLost  = "lease_lost"
	unrecorded = "unrecorded"
)

// record logs and counts an attempt's outcome, or why it could not be
// recorded.
func (w *Workers) record(ctx context.Context, log *slog.Logger, kind, outcome string, err error) {
	counted := outcome
	defer func() {
		ended(ctx, counted)
		if w.attempts != nil {
			w.attempts.Add(ctx, 1, metric.WithAttributes(
				attribute.String("kind", kind), attribute.String("outcome", counted)))
		}
	}()
	switch {
	case errors.Is(err, ErrLeaseLost):
		counted = leaseLost
		log.WarnContext(ctx, "job lease lost; its result is discarded", "outcome", outcome)
	case err != nil:
		counted = unrecorded
		log.WarnContext(ctx, "job outcome not recorded; the lease will lapse", "outcome", outcome, "error", err)
	default:
		log.DebugContext(ctx, "job finished", "outcome", outcome)
	}
}

// call runs h, turning a panic into an error so the job is retried rather
// than the process lost.
func call(ctx context.Context, log *slog.Logger, h Handler, j Job) (err error) {
	defer func() {
		if p := recover(); p != nil {
			log.Error(
				"job handler panicked",
				"panic",
				fmt.Sprint(p),
				"stack",
				string(debug.Stack()),
			)
			err = fmt.Errorf("%w: %v", errPanic, p)
		}
	}()
	return h(ctx, j)
}
