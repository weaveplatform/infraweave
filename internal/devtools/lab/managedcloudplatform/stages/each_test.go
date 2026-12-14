package stages

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

var errCloud = errors.New("the cloud failed")

func TestUnitEachNeverRunsMoreAtOnceThanTheBound(t *testing.T) {
	for _, c := range []struct {
		parallelism, clouds, want int
	}{{2, 5, 2}, {3, 2, 2}, {0, 3, 1}} {
		var active, most atomic.Int32
		started := make(chan struct{}, c.clouds)
		release := make(chan struct{})
		clouds := make([]string, c.clouds)
		for i := range clouds {
			clouds[i] = string(rune('a' + i))
		}
		done := make(chan error, 1)
		go func() {
			done <- Each(t.Context(), c.parallelism, clouds, func(context.Context, string) error {
				n := active.Add(1)
				for {
					m := most.Load()
					if n <= m || most.CompareAndSwap(m, n) {
						break
					}
				}
				started <- struct{}{}
				<-release
				active.Add(-1)
				return nil
			})
		}()
		for range c.want {
			<-started
		}
		close(release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if got := most.Load(); got != int32(c.want) { //nolint:gosec // a handful of clouds
			t.Errorf("parallelism %d over %d clouds ran %d at once, want %d", c.parallelism, c.clouds, got, c.want)
		}
	}
}

func TestUnitEachLetsEveryStartedCloudFinishAfterAFailure(t *testing.T) {
	failed := make(chan struct{})
	var mu sync.Mutex
	var finished []string
	err := Each(t.Context(), 3, []string{"a", "b", "c", "d"}, func(_ context.Context, cloud string) error {
		switch cloud {
		case "c":
			close(failed)
			return errCloud
		case "a", "b":
			// a and b are running when c fails, and end after it.
			<-failed
		}
		mu.Lock()
		finished = append(finished, cloud)
		mu.Unlock()
		if cloud == "a" {
			return errCloud
		}
		return nil
	})
	slices.Sort(finished)
	if !slices.Equal(finished, []string{"a", "b", "d"}) {
		t.Errorf("finished %v, want every cloud but the failed one", finished)
	}
	if !errors.Is(err, errCloud) || err.Error() != "a: the cloud failed\nc: the cloud failed" {
		t.Errorf("Each returned %q, want each failure in cloud order", err)
	}
}

func TestUnitEachStartsNothingAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	var ran []string
	err := Each(ctx, 1, []string{"a", "b", "c"}, func(_ context.Context, cloud string) error {
		ran = append(ran, cloud)
		cancel()
		return nil
	})
	if !slices.Equal(ran, []string{"a"}) {
		t.Errorf("ran %v after the cancellation", ran)
	}
	if !errors.Is(err, context.Canceled) || !strings.HasPrefix(err.Error(), "b: not started: ") ||
		!strings.Contains(err.Error(), "\nc: not started: ") {
		t.Errorf("Each returned %v", err)
	}
	if err := Each(ctx, 2, []string{"a"}, func(context.Context, string) error {
		t.Error("started a cloud on a cancelled context")
		return nil
	}); !errors.Is(err, context.Canceled) {
		t.Errorf("Each returned %v", err)
	}
}
