package source

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// archiver writes body for each fetch it records, or fails with err.
type archiver struct {
	fetches []port.Fetch
	sparse  [][]string
	body    string
	err     error
}

func (a *archiver) Archive(_ context.Context, f port.Fetch, sparse []string, w io.Writer) error {
	a.fetches, a.sparse = append(a.fetches, f), append(a.sparse, sparse)
	if a.err != nil {
		return a.err
	}
	_, err := io.WriteString(w, a.body)
	return err
}

// store keeps the sources store's objects in memory: pending ones Put
// wrote and live ones Commit made so, failing each call with its error.
type store struct {
	pending, live          map[string][]byte
	deleted                []string
	liveErr, upErr, putErr error
	commitErr, deleteErr   error
}

func newStore() *store { return &store{pending: map[string][]byte{}, live: map[string][]byte{}} }

func (s *store) Live(_ context.Context, n objectstore.Name, key string) (bool, error) {
	_, ok := s.live[string(n)+"/"+key]
	return ok, s.liveErr
}

func (s *store) Uploaded(_ context.Context, n objectstore.Name, key string) (bool, error) {
	_, ok := s.pending[string(n)+"/"+key]
	return ok, s.upErr
}

func (s *store) Put(_ context.Context, n objectstore.Name, key string, r io.Reader, size int64) (objectstore.Object, error) {
	if s.putErr != nil {
		return objectstore.Object{}, s.putErr
	}
	b, err := io.ReadAll(r)
	if err != nil || int64(len(b)) != size {
		return objectstore.Object{}, fmt.Errorf("read %d of %d bytes: %w", len(b), size, err)
	}
	s.pending[string(n)+"/"+key] = b
	return objectstore.Object{Size: size}, nil
}

func (s *store) Commit(_ context.Context, n objectstore.Name, key string) error {
	if s.commitErr != nil {
		return s.commitErr
	}
	k := string(n) + "/" + key
	s.live[k] = s.pending[k]
	delete(s.pending, k)
	return nil
}

func (s *store) Delete(_ context.Context, n objectstore.Name, key string) error {
	s.deleted = append(s.deleted, string(n)+"/"+key)
	delete(s.live, string(n)+"/"+key)
	return s.deleteErr
}

// TestUnitRunsSource checks a stack's run's source: an archive of the
// commit, fetched from the provider's URL with the integration's
// credential, sparse paths passed on and bounded by the request, put and
// committed under the account and the run; a second call that builds
// nothing; an archive a rolled-back handover put, committed without a
// second build; raw Git fetched with no credential; and each failure.
func TestUnitRunsSource(t *testing.T) {
	var repo port.Repository
	lent := func(f *credentialFixture) port.Source {
		return lender{minter{source: source{repo: &repo}, err: port.ErrCannotMint, revoked: &f.revoked}}
	}
	f := newCredentialFixture(t, lent)
	a, s := &archiver{body: "tar"}, newStore()
	f.svc.archiver, f.svc.objects = a, s
	req := runsapi.SourceRequest{Commit: "abc", SparsePaths: []string{"infra"}, MaxSize: 64}
	got, err := Runs{f.svc}.Source(t.Context(), f.acct, f.stack, f.run, req)
	key := f.acct.String() + "/" + f.run.String()
	if err != nil || got.Archive != key || string(s.live["sources/"+key]) != "tar" {
		t.Fatalf("the source = %+v, %v; live %v", got, err, s.live)
	}
	if len(a.fetches) != 1 || a.fetches[0].URL != "#abc" || a.fetches[0].Commit != "abc" ||
		a.fetches[0].Limit != 64 || a.fetches[0].Credential == nil ||
		string(a.fetches[0].Credential.Token) != "wide" || !slices.Equal(a.sparse[0], []string{"infra"}) {
		t.Errorf("fetched %+v with sparse %v", a.fetches, a.sparse)
	}
	if _, err := (Runs{f.svc}).Source(t.Context(), f.acct, f.stack, f.run, req); err != nil || len(a.fetches) != 1 {
		t.Errorf("a second source built again: %d fetches, %v", len(a.fetches), err)
	}

	s.pending["sources/"+key], s.live = []byte("kept"), map[string][]byte{}
	if _, err := (Runs{f.svc}).Source(t.Context(), f.acct, f.stack, f.run, req); err != nil ||
		len(a.fetches) != 1 || string(s.live["sources/"+key]) != "kept" {
		t.Errorf("a pending archive = %v, %d fetches, live %v", err, len(a.fetches), s.live)
	}

	var kinds []string
	var payload any
	f.svc.jobs = jobs{kinds: &kinds, payload: &payload}
	if err := f.svc.Release(t.Context(), f.acct, f.run); err != nil ||
		!slices.Equal(s.deleted, []string{"sources/" + key}) {
		t.Errorf("release = %v, deleted %v", err, s.deleted)
	}

	raw := newCredentialFixture(t, func(*credentialFixture) port.Source { return source{repo: &repo} })
	raw.svc.integrations = integrations{}
	ra := &archiver{body: "tar"}
	raw.svc.archiver, raw.svc.objects = ra, newStore()
	if _, err := (Runs{raw.svc}).Source(t.Context(), raw.acct, raw.stack, raw.run, req); err != nil ||
		len(ra.fetches) != 1 || ra.fetches[0].Credential != nil {
		t.Errorf("a raw Git source = %v, fetched %+v", err, ra.fetches)
	}

	errOver := fmt.Errorf("gitfetch: %w", port.ErrTooLarge)
	for name, c := range map[string]struct {
		edit func(f *credentialFixture, a *archiver, s *store)
		is   error
	}{
		"no archiver":        {func(f *credentialFixture, _ *archiver, _ *store) { f.svc.archiver = nil }, errNoArchiver},
		"a source too large": {func(_ *credentialFixture, a *archiver, _ *store) { a.err = errOver }, runsapi.ErrSourceTooLarge},
		"a failing fetch":    {func(_ *credentialFixture, a *archiver, _ *store) { a.err = errOffline }, errOffline},
		"a failing read":     {func(_ *credentialFixture, _ *archiver, s *store) { s.liveErr = errOffline }, errOffline},
		"a failing recovery": {func(_ *credentialFixture, _ *archiver, s *store) { s.upErr = errOffline }, errOffline},
		"a failing put":      {func(_ *credentialFixture, _ *archiver, s *store) { s.putErr = errOffline }, errOffline},
		"a failing commit":   {func(_ *credentialFixture, _ *archiver, s *store) { s.commitErr = errOffline }, errOffline},
		"a failing mint": {func(f *credentialFixture, _ *archiver, _ *store) {
			f.svc.providers["GITLAB"] = lender{minter{source: source{repo: &repo}, err: errOffline, revoked: &f.revoked}}
		}, errOffline},
		"a failing stack read": {func(f *credentialFixture, _ *archiver, _ *store) { f.svc.stacks = stacks{err: errOffline} }, errOffline},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCredentialFixture(t, lent)
			a, s := &archiver{body: "tar"}, newStore()
			f.svc.archiver, f.svc.objects = a, s
			c.edit(f, a, s)
			if _, err := (Runs{f.svc}).Source(t.Context(), f.acct, f.stack, f.run, req); !errors.Is(err, c.is) {
				t.Errorf("Source = %v, want %v", err, c.is)
			}
		})
	}

	failing := newCredentialFixture(t, lent)
	failing.svc.objects = &store{deleteErr: errOffline}
	if err := failing.svc.Release(t.Context(), failing.acct, failing.run); !errors.Is(err, errOffline) {
		t.Errorf("a failing delete = %v", err)
	}
}
