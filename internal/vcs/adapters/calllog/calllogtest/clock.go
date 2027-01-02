package calllogtest

import (
	"sync"
	"time"
)

// Elapsing returns a clock whose readings alternate between a fixed start
// and that start plus d. Transport reads the clock once before a request
// and once after it, so each request takes d by the clock whatever the
// real time it took.
func Elapsing(d time.Duration) func() time.Time {
	var (
		mu   sync.Mutex
		n    int
		base = time.Unix(0, 0)
	)
	return func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		n++
		if n%2 == 1 {
			return base
		}
		return base.Add(d)
	}
}
