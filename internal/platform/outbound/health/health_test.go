package health_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbound"
	"github.com/weaveplatform/infraweave/internal/platform/outbound/health"
	"github.com/weaveplatform/infraweave/internal/platform/outbox"
	"github.com/weaveplatform/infraweave/internal/platform/sql/schema"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
)

func TestMain(m *testing.M) { os.Exit(sqltest.Main(m, schema.Stream())) }

// reports keeps the internal errors a store appends.
type reports struct {
	mu   sync.Mutex
	docs []internalerror.Document
	err  error
}

func (r *reports) Append(_ context.Context, ev outbox.Event) (outbox.Event, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var doc internalerror.Document
	if err := json.Unmarshal(ev.Document, &doc); err != nil {
		return ev, err
	}
	if r.err == nil {
		r.docs = append(r.docs, doc)
	}
	return ev, r.err
}

var when = time.Date(2027, 1, 1, 12, 0, 0, 0, time.UTC)

func integration() outbound.Subject {
	return outbound.Subject{Account: kernel.NewAccountID(), Kind: internalerror.VCSIntegration, ID: kernel.NewULID()}
}

// keep stores one call for each of outcomes, a second apart from at on.
func keep(t *testing.T, s *health.Store, about outbound.Subject, at time.Time, outcomes ...string) {
	t.Helper()
	for i, outcome := range outcomes {
		c := outbound.Call{Subject: about, Ended: outcome}
		if c.Failed() {
			c.Code, c.Message = "401", fmt.Sprintf("refusal %d", i+1)
		}
		if err := s.Keep(t.Context(), c, at.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
}

func of(t *testing.T, s *health.Store, about outbound.Subject) health.Health {
	t.Helper()
	got, err := s.Of(t.Context(), about.Account, about.Kind, about.ID)
	if err != nil {
		t.Fatal(err)
	}
	return got[about.ID]
}

func TestAccHealthFollowsTheCalls(t *testing.T) {
	db, events := sqltest.Open(t).Primary(), &reports{}
	s := health.New(db, events, slog.New(slog.DiscardHandler))
	about, other := integration(), integration()
	if got := of(t, s, about); got != (health.Health{Status: health.Unknown}) {
		t.Errorf("before any call: %+v", got)
	}
	keep(t, s, about, when, "unauthorized", "unreachable")
	if got := of(t, s, about); got.Status != health.Unknown || got.Code != "401" || got.LastSuccess != nil {
		t.Errorf("after two failures: %+v", got)
	}
	keep(t, s, about, when, "ok", "server_error", "unauthorized")
	if got := of(t, s, about); got.Status != health.Healthy || !got.LastSuccess.Equal(when) {
		t.Errorf("after a success and two failures: %+v", got)
	}
	if len(events.docs) != 0 {
		t.Errorf("reported %+v", events.docs)
	}
	keep(t, s, about, when.Add(time.Minute), "unauthorized", "unauthorized", "unauthorized", "unauthorized")
	got := of(t, s, about)
	if got.Status != health.Failing || got.Message != "refusal 4" || !got.LastFailure.Equal(when.Add(63*time.Second)) {
		t.Errorf("after the failures: %+v", got)
	}
	if len(events.docs) != 1 || events.docs[0].Component != (internalerror.Component{Kind: about.Kind, ID: about.ID}) ||
		events.docs[0].Message != "401: refusal 1" || events.docs[0].Severity != internalerror.Error {
		t.Fatalf("reported %+v", events.docs)
	}
	keep(t, s, about, when.Add(2*time.Minute), "ok", "unauthorized", "unauthorized", "unauthorized")
	if len(events.docs) != 2 {
		t.Errorf("a second episode leaves %d reports", len(events.docs))
	}
	if got := of(t, s, other); got.Status != health.Unknown {
		t.Errorf("another integration has %+v", got)
	}
	if got := of(t, s, outbound.Subject{Account: other.Account, Kind: about.Kind, ID: about.ID}); got.Status != health.Unknown {
		t.Errorf("another account reads %+v", got)
	}
}

func TestAccHealthStoresASuccessOnceAMinute(t *testing.T) {
	s := health.New(sqltest.Open(t).Primary(), &reports{}, slog.New(slog.DiscardHandler))
	about := integration()
	for _, c := range []struct{ after, want time.Duration }{
		{0, 0},
		{59 * time.Second, 0},
		{60 * time.Second, 60 * time.Second},
	} {
		keep(t, s, about, when.Add(c.after), "ok")
		if got := of(t, s, about); got.LastSuccess == nil || !got.LastSuccess.Equal(when.Add(c.want)) {
			t.Errorf("after %s the last success is %v", c.after, got.LastSuccess)
		}
	}
}

func TestAccHealthOfTheInstallationIsNotReported(t *testing.T) {
	events := &reports{}
	s := health.New(sqltest.Open(t).Primary(), events, slog.New(slog.DiscardHandler))
	about := outbound.Subject{Kind: string(outbound.ObjectStore)}
	keep(t, s, about, when, "unreachable", "unreachable", "unreachable")
	if got := of(t, s, about); got.Status != health.Failing || len(events.docs) != 0 {
		t.Errorf("%+v, with %d reports", got, len(events.docs))
	}
}

// TestAccHealthCountsAcrossReplicas lets two stores on one database count the
// same failures at the same time.
func TestAccHealthCountsAcrossReplicas(t *testing.T) {
	db, events, about := sqltest.Open(t).Primary(), &reports{}, integration()
	var replicas sync.WaitGroup
	for range 2 {
		s := health.New(db, events, slog.New(slog.DiscardHandler))
		replicas.Go(func() {
			for range 5 {
				if err := s.Keep(t.Context(), outbound.Call{Subject: about, Ended: "unreachable", Code: "unreachable"}, when); err != nil {
					t.Error(err)
				}
			}
		})
	}
	replicas.Wait()
	if got := of(t, health.New(db, events, nil), about); got.Status != health.Failing || len(events.docs) != 1 {
		t.Errorf("%+v, with %d reports", got, len(events.docs))
	}
}

// TestAccHealthAndItsReportAreOneChange leaves the count at two when the
// report can't be made, so that the next failure makes it.
func TestAccHealthAndItsReportAreOneChange(t *testing.T) {
	broken := errors.New("broken")
	events := &reports{}
	s := health.New(sqltest.Open(t).Primary(), events, slog.New(slog.DiscardHandler))
	about := integration()
	keep(t, s, about, when, "unreachable", "unreachable")
	events.err = broken
	if err := s.Keep(t.Context(), outbound.Call{Subject: about, Ended: "unreachable"}, when); !errors.Is(err, broken) {
		t.Fatalf("answered %v", err)
	}
	if got := of(t, s, about); got.Status != health.Unknown {
		t.Errorf("without its report: %+v", got)
	}
	events.err = nil
	keep(t, s, about, when, "unreachable")
	if got := of(t, s, about); got.Status != health.Failing || len(events.docs) != 1 {
		t.Errorf("%+v, with %d reports", got, len(events.docs))
	}
}

// TestAccHealthWritesWhatIsLeft ends Run with calls waiting.
func TestAccHealthWritesWhatIsLeft(t *testing.T) {
	s := health.New(sqltest.Open(t).Primary(), &reports{}, slog.New(slog.DiscardHandler))
	about := integration()
	for range 3 {
		s.Record(outbound.Call{Subject: about, Ended: "unauthorized", Code: "401"})
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	s.Run(ended)
	if got := of(t, s, about); got.Status != health.Failing {
		t.Errorf("%+v", got)
	}
}

func TestUnitSuccessesLeaveRoomForFailures(t *testing.T) {
	t.Parallel()
	var logged bytes.Buffer
	s := health.New(nil, nil, slog.New(slog.NewTextHandler(&logged, nil)))
	for range 1000 {
		s.Record(outbound.Call{Subject: integration(), Ended: "ok"})
	}
	s.Record(outbound.Call{Subject: integration(), Ended: "unreachable"})
	if logged.Len() != 0 {
		t.Errorf("a failure found no room: %s", &logged)
	}
	for range 1000 {
		s.Record(outbound.Call{Subject: integration(), Ended: "unreachable"})
	}
	if !strings.Contains(logged.String(), "too many calls wait") {
		t.Error("a dropped failure is not logged")
	}
}

func TestAccHealthIsForgotten(t *testing.T) {
	db := sqltest.Open(t).Primary()
	s := health.New(db, &reports{}, slog.New(slog.DiscardHandler))
	one := integration()
	two := outbound.Subject{Account: one.Account, Kind: one.Kind, ID: kernel.NewULID()}
	keep(t, s, one, when, "ok")
	keep(t, s, two, when, "ok")
	if err := health.Delete(t.Context(), db, one.Account, one.Kind, one.ID); err != nil {
		t.Fatal(err)
	}
	if of(t, s, one).Status != health.Unknown || of(t, s, two).Status != health.Healthy {
		t.Error("deleting one integration's health forgets another's, or not its own")
	}
	if err := s.Purge(t.Context(), one.Account); err != nil {
		t.Fatal(err)
	}
	if of(t, s, two).Status != health.Unknown {
		t.Error("a deleted account's health is kept")
	}
}

func TestAccHealthNamesItsFailures(t *testing.T) {
	var logged bytes.Buffer
	pool := sqltest.Open(t).Primary()
	s := health.New(pool, &reports{}, slog.New(slog.NewTextHandler(&logged, nil)))
	about := integration()
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	for _, outcome := range []string{"ok", "unreachable"} {
		if err := s.Keep(ended, outbound.Call{Subject: about, Ended: outcome}, when); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: %v", outcome, err)
		}
	}
	if _, err := s.Of(ended, about.Account, about.Kind, about.ID); !errors.Is(err, context.Canceled) {
		t.Errorf("read: %v", err)
	}
	if err := s.Purge(ended, about.Account); !errors.Is(err, context.Canceled) {
		t.Errorf("purge: %v", err)
	}
	if err := health.Delete(ended, pool, about.Account, about.Kind, about.ID); !errors.Is(err, context.Canceled) {
		t.Errorf("delete: %v", err)
	}
	pool.Close()
	s.Record(outbound.Call{Subject: about, Ended: "unreachable", Code: http.StatusText(0)})
	s.Run(ended)
	if !strings.Contains(logged.String(), "was not kept") {
		t.Error("a failed write is not logged")
	}
	var none *health.Store
	if got := of(t, none, about); got.Status != health.Unknown {
		t.Errorf("no store knows %+v", got)
	}
}
