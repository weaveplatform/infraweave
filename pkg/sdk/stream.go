package sdk

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/pkg/client/api"
)

// Message is one message of a stream. Data is what Type names:
//
//   - state: api.RunStateEntered
//   - log: api.RunLogLines
//   - run_updated: api.EventRunUpdated
//   - drift_detected: api.EventDriftDetected
//   - policy_evaluated: api.EventPolicyEvaluated
//   - worker_updated: api.EventWorkerUpdated
//   - reset: api.StreamReset, after which the caller reads the current state
//
// A type this SDK does not know has its json.RawMessage. ID, given as a
// stream's lastEventID, goes on after the message.
type Message struct {
	ID   string
	Type string
	Data any
}

// reconnectAfter is the wait before a stream is opened again until the server
// names one.
const reconnectAfter = 3 * time.Second

// RunLogsStream yields a run's log, from its beginning or after lastEventID
// when it is not empty, until the run has ended, with escape sequences left
// out when sanitize is set. Like each stream, it connects again after a
// dropped connection and goes on after the last message; an error is yielded
// once, when the server refuses the stream or stays away for as many
// attempts as the client's Retry allows, and ends the iteration.
func (c *Client) RunLogsStream(ctx context.Context, run string, sanitize bool, lastEventID string) iter.Seq2[Message, error] {
	return c.follow(ctx, lastEventID, func(ctx context.Context, last *string) (*http.Response, error) {
		return c.API.RunLogsStream(ctx, run, &api.RunLogsStreamParams{Sanitize: &sanitize, LastEventID: last})
	})
}

// RunStream yields what happens to a run, from now on or after lastEventID.
func (c *Client) RunStream(ctx context.Context, run, lastEventID string) iter.Seq2[Message, error] {
	return c.follow(ctx, lastEventID, func(ctx context.Context, last *string) (*http.Response, error) {
		return c.API.RunStream(ctx, run, &api.RunStreamParams{LastEventID: last})
	})
}

// StackRunsStream yields what happens to a stack's runs, from now on or after
// lastEventID.
func (c *Client) StackRunsStream(ctx context.Context, stack, lastEventID string) iter.Seq2[Message, error] {
	return c.follow(ctx, lastEventID, func(ctx context.Context, last *string) (*http.Response, error) {
		return c.API.StackRunsStream(ctx, stack, &api.StackRunsStreamParams{LastEventID: last})
	})
}

// WorkerPoolStream yields what happens to a private pool's runs and workers,
// from now on or after lastEventID.
func (c *Client) WorkerPoolStream(ctx context.Context, pool, lastEventID string) iter.Seq2[Message, error] {
	return c.follow(ctx, lastEventID, func(ctx context.Context, last *string) (*http.Response, error) {
		return c.API.WorkerPoolStream(ctx, pool, &api.WorkerPoolStreamParams{LastEventID: last})
	})
}

// PublicWorkerPoolStream yields what happens to the account's runs on the
// public pool, from now on or after lastEventID.
func (c *Client) PublicWorkerPoolStream(ctx context.Context, lastEventID string) iter.Seq2[Message, error] {
	return c.follow(ctx, lastEventID, func(ctx context.Context, last *string) (*http.Response, error) {
		return c.API.PublicWorkerPoolStream(ctx, &api.PublicWorkerPoolStreamParams{LastEventID: last})
	})
}

// errStopped ends an iteration whose caller has had enough.
var errStopped = errors.New("sdk: the caller stopped")

// following is one iteration's place across its connections.
type following struct {
	last string
	wait time.Duration
}

func (c *Client) follow(ctx context.Context, last string, open func(context.Context, *string) (*http.Response, error)) iter.Seq2[Message, error] {
	return func(yield func(Message, error) bool) {
		f := &following{last: last, wait: reconnectAfter}
		for failed := 0; ; {
			opened, finished, err := f.connect(ctx, open, yield)
			if finished || errors.Is(err, errStopped) {
				return
			}
			if opened {
				failed = 0
			} else {
				failed++
			}
			if ctx.Err() == nil && err != nil && (refused(err) || failed >= max(c.retry.Attempts, 1)) {
				yield(Message{}, err)
				return
			}
			t := time.NewTimer(f.wait)
			select {
			case <-ctx.Done():
				t.Stop()
				yield(Message{}, fmt.Errorf("sdk: stream: %w", ctx.Err()))
				return
			case <-t.C:
			}
		}
	}
}

// refused is whether err would be answered again: a message that cannot be
// read, or a status that is not a server's absence.
func refused(err error) bool {
	if errors.Is(err, errMessage) {
		return true
	}
	status := 0
	if p, ok := AsProblem(err); ok {
		status = p.Status
	}
	var h *HTTPError
	if errors.As(err, &h) {
		status = h.Status
	}
	switch status {
	case 0, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return false
	}
	return true
}

// errMessage reports a message that is not what its type says.
var errMessage = errors.New("sdk: malformed stream message")

// connect opens the stream once and yields its messages until it closes. It
// reports whether the server answered the stream, and whether it is complete.
func (f *following) connect(ctx context.Context, open func(context.Context, *string) (*http.Response, error), yield func(Message, error) bool) (opened, finished bool, err error) {
	var last *string
	if f.last != "" {
		last = &f.last
	}
	resp, err := open(ctx, last)
	if err != nil {
		return false, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			return false, false, fmt.Errorf("sdk: stream: %w", err)
		}
		return false, false, Check(resp, body)
	}
	lines := bufio.NewReader(resp.Body)
	for {
		b, err := f.block(lines)
		if err != nil {
			// The next connection goes on after the last message.
			return true, false, nil //nolint:nilerr // a dropped connection is no failure
		}
		if b.data == "" {
			continue
		}
		if b.kind == "end" {
			var end api.StreamEnd
			if err := json.Unmarshal([]byte(b.data), &end); err != nil {
				return true, false, fmt.Errorf("%w: end: %w", errMessage, err)
			}
			return true, end.Reason == api.StreamEndReasonFinished, nil
		}
		data, err := decode(b.kind, []byte(b.data))
		if err != nil {
			return true, false, err
		}
		if !yield(Message{ID: f.last, Type: b.kind, Data: data}, nil) {
			return true, false, errStopped
		}
	}
}

// block is one server-sent event's type and data.
type block struct{ kind, data string }

// block reads to the next blank line. An ID counts once its block is whole,
// with or without data.
func (f *following) block(lines *bufio.Reader) (block, error) {
	var b block
	last := f.last
	for {
		line, err := lines.ReadString('\n')
		if err != nil {
			return b, fmt.Errorf("sdk: stream: %w", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "" {
			f.last = last
			return b, nil
		}
		name, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch name {
		case "id":
			last = value
		case "event":
			b.kind = value
		case "data":
			b.data += value
		case "retry":
			if ms, err := strconv.Atoi(value); err == nil && ms >= 0 {
				f.wait = time.Duration(ms) * time.Millisecond
			}
		}
	}
}

// decoders read the data of each message type;
// TestUnitStreamMessageTypes holds them to the API's description.
var decoders = map[string]func([]byte) (any, error){
	"state":            decoder[api.RunStateEntered],
	"log":              decoder[api.RunLogLines],
	"run_updated":      decoder[api.EventRunUpdated],
	"drift_detected":   decoder[api.EventDriftDetected],
	"policy_evaluated": decoder[api.EventPolicyEvaluated],
	"worker_updated":   decoder[api.EventWorkerUpdated],
	"reset":            decoder[api.StreamReset],
	"end":              decoder[api.StreamEnd],
}

func decoder[T any](data []byte) (any, error) {
	var v T
	err := json.Unmarshal(data, &v)
	return v, err //nolint:wrapcheck // decode names the message
}

func decode(kind string, data []byte) (any, error) {
	read, known := decoders[kind]
	if !known {
		return json.RawMessage(data), nil
	}
	v, err := read(data)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", errMessage, kind, err)
	}
	return v, nil
}
