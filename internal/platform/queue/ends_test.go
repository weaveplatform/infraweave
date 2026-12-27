package queue_test

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/queue"
)

func TestUnitAJobEndsWithItsLastFailure(t *testing.T) {
	refused := errors.New("refused")
	for _, tt := range []struct {
		name    string
		attempt int
		err     error
		want    bool
	}{
		{"success on the last attempt", 5, nil, false},
		{"an attempt with more to come", 4, refused, false},
		{"the last attempt", 5, refused, true},
		{"a snooze on the last attempt", 5, queue.Snooze(time.Minute), false},
		{"a permanent failure on the first", 1, queue.Permanent(refused), true},
		{"a wrapped permanent failure", 1, fmt.Errorf("deliver: %w", queue.Permanent(refused)), true},
	} {
		if got := (queue.Job{Attempt: tt.attempt, MaxAttempts: 5}).Ends(tt.err); got != tt.want {
			t.Errorf("%s ends the job: %t, want %t", tt.name, got, tt.want)
		}
	}
}
