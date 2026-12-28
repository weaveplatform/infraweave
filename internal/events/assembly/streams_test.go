package assembly

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/sql/notify"
)

func TestUnitSettingsStreams(t *testing.T) {
	if got := DefaultStreams(); got != (StreamSettings{MaxPerIdentity: 20, MaxPerReplica: 10_000, Buffer: 1 << 20}) || got.Validate() != nil {
		t.Errorf("defaults %+v, %v", got, got.Validate())
	}
	err := (StreamSettings{MaxPerReplica: -1}).Validate()
	for _, name := range []string{"max_per_identity", "max_per_replica", "buffer"} {
		if !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), "events.streams."+name) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// TestAccStreamsOfTheDomain checks that a stream sends nothing to a request
// that no credential admitted, and that a stopped domain ends each stream.
func TestAccStreamsOfTheDomain(t *testing.T) {
	w := newWorld(t)
	d := w.server(nil).domain
	ctx, cancel := context.WithCancel(t.Context())
	messages, watched := make(chan notify.Message), make(chan struct{})
	go func() {
		defer close(watched)
		d.WatchStreams(ctx, &notify.Subscription{C: messages}, &notify.Subscription{C: messages})
	}()
	messages <- notify.Message{Resync: true}
	cancel()
	<-watched

	follow := func() string {
		request := kernel.WithPrincipal(t.Context(), kernel.Principal{Kind: kernel.PrincipalUser, AccountID: w.account})
		res, err := d.API().PublicWorkerPoolStream(request, api.PublicWorkerPoolStreamRequestObject{})
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		if err := res.VisitPublicWorkerPoolStreamResponse(rec); err != nil || rec.Code != http.StatusOK {
			t.Errorf("answered %d, %v", rec.Code, err)
		}
		return rec.Body.String()
	}
	if got := follow(); !strings.Contains(got, `"unauthenticated"`) || strings.Count(got, "event:") != 1 {
		t.Errorf("without a credential it sent %q", got)
	}
	d.StopStreams()
	if got := follow(); !strings.Contains(got, `"shutdown"`) {
		t.Errorf("a stopped server sent %q", got)
	}
}
