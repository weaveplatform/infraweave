package streaming

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

// patience is how long a full buffer waits for its client to read, so one
// that reads a long log slower than it is stored is not cut off.
const patience = 10 * time.Second

// queue holds what a stream has read and not sent, up to limit bytes, or one
// message of any size.
type queue struct {
	limit int
	// held is set while the messages wait for their reader's access, which is
	// not the client's slowness.
	held atomic.Bool

	mu       sync.Mutex
	messages []Message
	size     int
	reason   string
	filled   chan struct{}
	room     chan struct{}
}

func newQueue(limit int) *queue {
	return &queue{limit: limit, filled: make(chan struct{}, 1), room: make(chan struct{}, 1)}
}

// push adds m, once there is room for it. It answers false when ctx ends, or
// when the client made no room for patience, which ends the queue.
func (q *queue) push(ctx context.Context, m Message) bool {
	waiting := time.NewTimer(patience)
	defer waiting.Stop()
	for !q.add(m) {
		select {
		case <-ctx.Done():
			return false
		case <-q.room:
			waiting.Reset(patience)
		case <-waiting.C:
			if q.held.Load() {
				waiting.Reset(patience)
				continue
			}
			q.end(SlowConsumer)
			return false
		}
	}
	return true
}

func (q *queue) add(m Message) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	// Only the last place counts of several that no message separates.
	if n := len(q.messages); m.Type == "" && n > 0 && q.messages[n-1].Type == "" {
		q.messages[n-1] = m
		return true
	}
	if len(q.messages) > 0 && q.size+m.size() > q.limit {
		return false
	}
	q.messages, q.size = append(q.messages, m), q.size+m.size()
	signal(q.filled)
	return true
}

// end tells the reader why nothing is added any more.
func (q *queue) end(reason string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if reason != Finished {
		q.messages, q.size = nil, 0
	}
	q.reason = reason
	signal(q.filled)
}

// peek is the next message, or why there is none any more.
func (q *queue) peek() (m Message, ok bool, reason string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.messages) == 0 {
		return Message{}, false, q.reason
	}
	return q.messages[0], true, ""
}

// drop removes the message peek answered, unless end has.
func (q *queue) drop() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.messages) == 0 {
		return
	}
	q.size -= q.messages[0].size()
	q.messages[0] = Message{}
	q.messages = q.messages[1:]
	signal(q.room)
}
