package http

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/streaming"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/moving"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Streams opens a stream; *streaming.Service is one.
type Streams interface {
	Open(ctx context.Context, p kernel.Principal, subject streaming.Subject, last string) (*streaming.Stream, error)
}

// Stacks finds the stack a stream follows; stacksapi.Stacks is one.
type Stacks interface {
	BySlug(ctx context.Context, account kernel.AccountID, slug string) (stacksapi.Stack, error)
}

// Reconnect is how long a client waits before it connects again.
const Reconnect = 3 * time.Second

// limitedRetryAfter is what a caller with too many streams is told to wait. A
// slot frees when a stream ends, which no window says.
const limitedRetryAfter = 15 * time.Second

// answer is the response of each stream operation.
type answer func(http.ResponseWriter)

func (a answer) VisitRunLogsStreamResponse(w http.ResponseWriter) error { return a.visit(w) }

func (a answer) VisitRunStreamResponse(w http.ResponseWriter) error { return a.visit(w) }

func (a answer) VisitStackRunsStreamResponse(w http.ResponseWriter) error { return a.visit(w) }

func (a answer) VisitWorkerPoolStreamResponse(w http.ResponseWriter) error { return a.visit(w) }

func (a answer) VisitPublicWorkerPoolStreamResponse(w http.ResponseWriter) error { return a.visit(w) }

// visit answers no error: the response has begun, so nothing can answer one.
func (a answer) visit(w http.ResponseWriter) error {
	a(w)
	return nil
}

// RunLogsStream follows a run's log.
func (s Server) RunLogsStream(ctx context.Context, req api.RunLogsStreamRequestObject) (api.RunLogsStreamResponseObject, error) {
	subject := streaming.Subject{Kind: streaming.RunLogs, Sanitize: req.Params.Sanitize != nil && *req.Params.Sanitize}
	return s.stream(ctx, subject, req.RunId, req.Params.LastEventID)
}

// RunStream follows a run's state.
func (s Server) RunStream(ctx context.Context, req api.RunStreamRequestObject) (api.RunStreamResponseObject, error) {
	return s.stream(ctx, streaming.Subject{Kind: streaming.Run}, req.RunId, req.Params.LastEventID)
}

// StackRunsStream follows the state of a stack's runs.
func (s Server) StackRunsStream(ctx context.Context, req api.StackRunsStreamRequestObject) (api.StackRunsStreamResponseObject, error) {
	p, err := observer(ctx)
	if err != nil {
		return nil, err
	}
	stack, err := s.stacks.BySlug(ctx, p.AccountID, req.StackId)
	if errors.Is(err, stacksapi.ErrNotFound) {
		return nil, problem.NotFound.Error("No such stack in this account.") //nolint:wrapcheck // a problem, answered as it is
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // the stacks domain names the read
	}
	return s.stream(ctx, streaming.Subject{Kind: streaming.StackRuns}, stack.ID.String(), req.Params.LastEventID)
}

// WorkerPoolStream follows a private pool's queue and its workers.
func (s Server) WorkerPoolStream(ctx context.Context, req api.WorkerPoolStreamRequestObject) (api.WorkerPoolStreamResponseObject, error) {
	return s.stream(ctx, streaming.Subject{Kind: streaming.WorkerPool}, req.WorkerPoolId, req.Params.LastEventID)
}

// PublicWorkerPoolStream follows the account's runs on the public pool.
func (s Server) PublicWorkerPoolStream(ctx context.Context, req api.PublicWorkerPoolStreamRequestObject) (api.PublicWorkerPoolStreamResponseObject, error) {
	return s.stream(ctx, streaming.Subject{Kind: streaming.PublicPool}, "", req.Params.LastEventID)
}

// observer is the caller, who is no run: a run's own token reads neither runs
// nor pools.
func observer(ctx context.Context) (kernel.Principal, error) {
	p, err := principal(ctx)
	if err == nil && p.Kind == kernel.PrincipalRun {
		refused := problem.Forbidden.New("In-run API tokens cannot follow runs or worker pools.")
		refused.Action = string(accessapi.ActionSpaceRead)
		return p, &problem.Error{Problem: refused}
	}
	return p, err
}

// stream opens subject, whose id is empty when it has none.
func (s Server) stream(ctx context.Context, subject streaming.Subject, id string, last *string) (answer, error) {
	p, err := observer(ctx)
	if err != nil {
		return nil, err
	}
	if id != "" {
		if subject.ID, err = kernel.ParseULID(id); err != nil {
			return nil, problem.NotFound.Error("No such run or worker pool in this account.") //nolint:wrapcheck // a problem, answered as it is
		}
	}
	after := ""
	if last != nil {
		after = *last
	}
	stream, err := s.streams.Open(ctx, p, subject, after)
	if errors.Is(err, streaming.ErrLimit) {
		return limited, nil
	}
	if err != nil {
		return nil, err //nolint:wrapcheck // a problem, or named by the read that failed
	}
	return func(w http.ResponseWriter) {
		if err := stream.Run(ctx, &sink{w: w, moving: moving.Start(w, moving.Stall, false), rc: http.NewResponseController(w)}); err != nil {
			s.log.ErrorContext(ctx, "events: a stream could not go on", slog.String("stream", string(subject.Kind)), slog.Any("error", err))
		}
	}, nil
}

func limited(w http.ResponseWriter) {
	w.Header().Set("Retry-After", strconv.Itoa(int(limitedRetryAfter/time.Second)))
	problem.Write(w, problem.RateLimited.New("As many streams are open as events.streams allows; close one, or poll."))
}

// sink writes a stream as server-sent events. Each write gives the client
// moving.Stall to take it, past the listener's own limit.
type sink struct {
	w      http.ResponseWriter
	rc     *http.ResponseController
	moving moving.Deadlines
}

func (s *sink) Open(id string) error {
	h := s.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")
	s.w.WriteHeader(http.StatusOK)
	return s.write(streaming.Message{ID: id}, "retry: "+strconv.FormatInt(Reconnect.Milliseconds(), 10)+"\n")
}

func (s *sink) Send(m streaming.Message) error { return s.write(m, "") }

func (s *sink) Comment(id string) error { return s.write(streaming.Message{ID: id}, ":\n") }

// write writes one block. A block without data gives a client its ID and no
// message.
func (s *sink) write(m streaming.Message, before string) error {
	var b strings.Builder
	b.Grow(len(m.ID) + len(m.Type) + len(m.Data) + 32)
	b.WriteString(before)
	for _, field := range [][2]string{{"id: ", m.ID}, {"event: ", m.Type}, {"data: ", string(m.Data)}} {
		if field[1] != "" {
			b.WriteString(field[0] + field[1] + "\n")
		}
	}
	b.WriteString("\n")
	s.moving.Step()
	if _, err := s.w.Write([]byte(b.String())); err != nil {
		return err //nolint:wrapcheck // the connection's own error
	}
	return s.rc.Flush() //nolint:wrapcheck // as above
}
