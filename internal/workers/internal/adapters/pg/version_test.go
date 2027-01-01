package pg_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/workers/internal/core/pool"
	"github.com/weaveplatform/infraweave/internal/workers/internal/core/worker"
)

// TestAccPollStoresTheVersion polls with no version, which keeps the
// registered one, and with another, which replaces it.
func TestAccPollStoresTheVersion(t *testing.T) {
	f := newFixture(t)
	p, err := f.svc.Create(t.Context(), f.admin, pool.Input{Name: "Builders"}, f.csr)
	if err != nil {
		t.Fatal(err)
	}
	w := f.newWorker(t, p, time.Now())
	for _, tc := range []struct{ polled, want string }{
		{"", w.Version}, {"9.8.7", "9.8.7"}, {"", "9.8.7"},
	} {
		got, _, err := f.store.Seen(t.Context(), w.ID, w.Serial, worker.Heartbeat{Version: tc.polled}, time.Now())
		if err != nil || got.Version != tc.want {
			t.Errorf("polled %q: version %q, %v, want %q", tc.polled, got.Version, err, tc.want)
		}
	}
}

// TestAccPollStoresTheResources polls without figures, which keeps the last
// reported and their time, and with them, which replaces both.
func TestAccPollStoresTheResources(t *testing.T) {
	f := newFixture(t)
	p, err := f.svc.Create(t.Context(), f.admin, pool.Input{Name: "Builders"}, f.csr)
	if err != nil {
		t.Fatal(err)
	}
	w, at := f.newWorker(t, p, time.Now()), time.Now().UTC().Truncate(time.Second)
	first := worker.Resources{CPUUtilization: 0.25, MemoryUsed: 1 << 40, MemoryTotal: 1 << 41, DiskUsed: 3, DiskTotal: 4}
	idle := worker.Resources{}
	want := first
	want.At = at.Add(time.Minute)
	zero := worker.Resources{At: at.Add(3 * time.Minute)}
	for i, tc := range []struct{ polled, want *worker.Resources }{{nil, nil}, {&first, &want}, {nil, &want}, {&idle, &zero}} {
		got, _, err := f.store.Seen(t.Context(), w.ID, w.Serial, worker.Heartbeat{Resources: tc.polled}, at.Add(time.Duration(i)*time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		if got.Resources != nil {
			got.Resources.At = got.Resources.At.UTC()
		}
		if !reflect.DeepEqual(got.Resources, tc.want) {
			t.Errorf("poll %d: %+v, want %+v", i, got.Resources, tc.want)
		}
	}
}

// TestAccVersionStatusSearch holds the version status the database computes,
// for the search and the count, to the one worker.Release does.
func TestAccVersionStatusSearch(t *testing.T) {
	f := newFixture(t)
	p, err := f.svc.Create(t.Context(), f.admin, pool.Input{Name: "Builders"}, f.csr)
	if err != nil {
		t.Fatal(err)
	}
	versions := []string{
		"1.10.3", "v1.10.0", "1.11", "2.0.0", "1.9.9", "1.8.0", "0.10.0", "devel", "1.10-rc1", "1", "99999999999.1.0",
	}
	for i, v := range versions {
		w := f.newWorker(t, p, time.Now().Add(time.Duration(i)*time.Second))
		if _, _, err := f.store.Seen(t.Context(), w.ID, w.Serial, worker.Heartbeat{Version: v}, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	for _, server := range []string{"v1.10.2", "1.0.0", "devel"} {
		release := worker.ParseRelease(server)
		store := f.store.Serving(release)
		want := map[worker.VersionStatus]int{}
		for _, v := range versions {
			want[release.Status(v)]++
		}
		for _, status := range []worker.VersionStatus{worker.VersionCurrent, worker.VersionBehind, worker.VersionUnsupported} {
			got, err := store.SearchWorkers(t.Context(), f.acct, p.ID, p.Space, search.Input{
				Predicates: []search.Predicate{{
					Field: "versionStatus", Constraint: search.Constraint{EnumEquals: []string{string(status)}},
				}},
				OrderBy: []search.Order{{Field: "versionStatus"}, {Field: "version"}},
			})
			if err != nil || len(got.Edges) != want[status] {
				t.Errorf("%s server: %d workers are %s, %v, want %d", server, len(got.Edges), status, err, want[status])
			}
			for _, e := range got.Edges {
				if release.Status(e.Node.Version) != status {
					t.Errorf("%s server: the search calls %q %s", server, e.Node.Version, status)
				}
			}
		}
		counts, err := store.Outdated(t.Context())
		if err != nil || len(counts) != 1 || counts[0].Public || counts[0].Pool != p.ID ||
			counts[0].Workers != len(versions)-want[worker.VersionCurrent] {
			t.Errorf("%s server: outdated %+v, %v", server, counts, err)
		}
	}
}
