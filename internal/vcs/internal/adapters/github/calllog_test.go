package github_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/vcs/githubfake"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/calllog"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/github"
)

type callLines struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *callLines) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p) //nolint:wrapcheck // bytes.Buffer never fails
}

func (l *callLines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// TestUnitCallLogNamesStalledAndFailedCalls checks that a call GitHub
// leaves unanswered until the caller gives up and one it fails each leave
// a line naming the route template, that a fast call leaves none, and that
// no line carries the App's JWT.
func TestUnitCallLogNamesStalledAndFailedCalls(t *testing.T) {
	for _, c := range []struct {
		name  string
		fault githubfake.Fault
		want  string
	}{
		{"fast", githubfake.None, ""},
		{"stalled", githubfake.Hang, `operation="GET /app" status=0`},
		{"failed", githubfake.ServerError, `operation="GET /app" status=502`},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newLab(t)
			var out callLines
			gh := github.New(github.Options{RootCAs: l.srv.Pool(), Log: slog.New(slog.NewTextHandler(&out, nil))})
			l.fake.Fail(c.fault, time.Hour)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = gh.App(ctx, l.in)
			}()
			// The caller gives up once the fake holds the request, not after a
			// wall-clock bound a slow runner can overrun before the request is sent.
			if c.fault == githubfake.Hang {
				awaitRequest(l.fake, done)
				cancel()
			}
			<-done
			got := out.String()
			if c.want == "" {
				if got != "" {
					t.Errorf("a fast call logged %s", got)
				}
				return
			}
			if !strings.Contains(got, calllog.Message) || !strings.Contains(got, c.want) ||
				!strings.Contains(got, "provider=GITHUB") || !strings.Contains(got, "duration=") {
				t.Errorf("logged %s, want a line with %s", got, c.want)
			}
			if strings.Contains(got, "Bearer") || strings.Contains(got, "eyJ") {
				t.Errorf("the line carries the App's JWT: %s", got)
			}
		})
	}
}

// awaitRequest returns once f has received a request or done is closed.
func awaitRequest(f *githubfake.Fake, done <-chan struct{}) {
	for f.Requests() == 0 {
		select {
		case <-done:
			return
		case <-time.After(time.Millisecond):
		}
	}
}
