package gitlab_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/vcs/gitlabfake"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/calllog"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/adapters/gitlab"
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

// TestUnitCallLogNamesStalledAndFailedCalls checks that a call GitLab
// leaves unanswered until the caller gives up and one it fails each leave
// a line naming the route template, that a fast call leaves none, and that
// no line carries the token or the project the template leaves out.
func TestUnitCallLogNamesStalledAndFailedCalls(t *testing.T) {
	for _, c := range []struct {
		name  string
		fault gitlabfake.Fault
		want  string
	}{
		{"fast", gitlabfake.None, ""},
		{"stalled", gitlabfake.Hang, `operation="GET /projects/{project}/repository/commits/{commit}" status=0`},
		{"failed", gitlabfake.ServerError, `operation="GET /projects/{project}/repository/commits/{commit}" status=502`},
	} {
		t.Run(c.name, func(t *testing.T) {
			l := newLab(t)
			var out callLines
			gl := gitlab.New(gitlab.Options{RootCAs: l.srv.Pool(), Log: slog.New(slog.NewTextHandler(&out, nil))})
			l.fake.Fail(c.fault, time.Hour)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan struct{})
			go func() {
				defer close(done)
				_, _ = gl.ResolveRef(ctx, l.repo.Repo, "main")
			}()
			// The caller gives up once the fake holds the request, not after a
			// wall-clock bound a slow runner can overrun before the request is sent.
			if c.fault == gitlabfake.Hang {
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
				!strings.Contains(got, "provider=GITLAB") || !strings.Contains(got, "duration=") {
				t.Errorf("logged %s, want a line with %s", got, c.want)
			}
			if strings.Contains(got, l.token) || strings.Contains(got, "platform") {
				t.Errorf("the line carries the token or the project: %s", got)
			}
		})
	}
}

// awaitRequest returns once f has received a request or done is closed.
func awaitRequest(f *gitlabfake.Fake, done <-chan struct{}) {
	for f.Requests() == 0 {
		select {
		case <-done:
			return
		case <-time.After(time.Millisecond):
		}
	}
}
