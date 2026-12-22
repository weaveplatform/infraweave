package hostedvcsproviders_test

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/azuredevops"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/bitbucketcloud"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/bitbucketdatacenter"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/github"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders/gitlab"
)

// reapable is a hosted provider of the tests whose sweep records the host
// each call is given.
type reapable struct {
	*provider
	stale, swept []string
	remaining    []string
	err          error
	hosts        []hostedvcsproviders.Host
}

func (r *reapable) SweepVariables() []string { return []string{"LAB_TEST_SPACE", "LAB_TEST_TOKEN"} }

func (r *reapable) Stale(_ context.Context, h hostedvcsproviders.Host) ([]string, error) {
	r.hosts = append(r.hosts, h)
	return r.stale, r.err
}

func (r *reapable) Sweep(_ context.Context, h hostedvcsproviders.Host) ([]string, error) {
	r.hosts = append(r.hosts, h)
	return r.swept, r.err
}

func (r *reapable) SweptRemaining(_ context.Context, h hostedvcsproviders.Host, names []string) (hostedvcsproviders.Remaining, error) {
	r.hosts = append(r.hosts, h)
	return hostedvcsproviders.Remaining{Repositories: slices.Clone(r.remaining), Hooks: []string{}}, r.err
}

func newReapable() *reapable {
	p := newProvider()
	p.spec = hostedvcsproviders.Spec{
		Name: "test-hosted", Adapter: "testhosted", Test: "TestE2ETestHostedSourceContract", Delivery: hostedvcsproviders.Tunnel,
		Prerequisites: []hostedvcsproviders.Prerequisite{
			{Env: "LAB_TEST_SPACE", Setting: "VCS_TEST_SPACE"},
			{Env: "LAB_TEST_TOKEN", Setting: "VCS_TEST_TOKEN", Secret: true},
			{Env: "LAB_TEST_APP", Setting: "VCS_TEST_APP", Secret: true},
		},
	}
	return &reapable{provider: p}
}

// A sweep without a remove lists what it would delete and deletes nothing.
func TestUnitASweepWithoutARemoveListsWhatItWouldDelete(t *testing.T) {
	now := time.Now()
	old := hostedvcsproviders.RepositoryPrefix + strconv.FormatInt(now.Add(-48*time.Hour).Unix(), 10) + "-run"
	fresh := hostedvcsproviders.RepositoryPrefix + strconv.FormatInt(now.Unix(), 10) + "-run"
	got, err := hostedvcsproviders.SweepStale(t.Context(), hostedvcsproviders.Host{Now: func() time.Time { return now }}, []string{"unrelated", old, fresh}, nil)
	if err != nil || !slices.Equal(got, []string{old}) {
		t.Errorf("a listing = %v, %v; want %s", got, err, old)
	}
}

// The reaper sweeps each registered provider in the form it reaches
// without a container, and none that lives in a container on the runner.
func TestUnitTheReaperSweepsEveryHostedProviderAndNoContainer(t *testing.T) {
	r := hostedvcsproviders.MustRegistry(github.Provider{}, gitlab.Provider{}, bitbucketcloud.Provider{}, azuredevops.Provider{}, bitbucketdatacenter.Provider{})
	sweeps := r.StaleSweeps(hostedvcsproviders.Host{Getenv: func(string) string { return "" }})
	names := make([]string, 0, len(sweeps))
	for _, s := range sweeps {
		names = append(names, s.Provider())
	}
	if want := []string{"github", "gitlab", "bitbucket-cloud", "azure-devops"}; !slices.Equal(names, want) {
		t.Errorf("the reaper sweeps %v; want %v", names, want)
	}
}

// A sweep names the variables it reads that are unset, and the values of
// those its spec keeps as secrets, which no record may show.
func TestUnitAStaleSweepNamesItsUnsetVariablesAndItsSecrets(t *testing.T) {
	p := newReapable()
	env := map[string]string{"LAB_TEST_TOKEN": "tok-3f9a", "LAB_TEST_APP": "app-key"}
	s := hostedvcsproviders.MustRegistry(p).StaleSweeps(hostedvcsproviders.Host{Getenv: func(k string) string { return env[k] }})[0]
	if got := s.Unset(); !slices.Equal(got, []string{"LAB_TEST_SPACE"}) {
		t.Errorf("unset %v; want LAB_TEST_SPACE alone, as the sweep reads no App", got)
	}
	if got := s.Secrets(); len(got) != 1 || got["LAB_TEST_TOKEN"] != "tok-3f9a" {
		t.Errorf("secrets %v; want the token the sweep reads alone", got)
	}
	env["LAB_TEST_SPACE"] = "  "
	if got := s.Unset(); !slices.Equal(got, []string{"LAB_TEST_SPACE"}) {
		t.Errorf("a blank variable is set: %v", got)
	}
	env["LAB_TEST_SPACE"] = "space"
	if got := s.Unset(); len(got) != 0 {
		t.Errorf("unset %v with every variable set", got)
	}
}

// A sweep passes the provider its host, with a clock and a wait when the
// host gives none, and returns what the provider lists, sweeps and finds
// remaining.
func TestUnitAStaleSweepRunsTheProvidersSweepThroughItsHost(t *testing.T) {
	p := newReapable()
	p.stale, p.swept, p.remaining = []string{"a", "b"}, []string{"a"}, []string{"a"}
	s := hostedvcsproviders.MustRegistry(p).StaleSweeps(hostedvcsproviders.Host{Getenv: func(string) string { return "" }})[0]
	if got, err := s.Stale(t.Context()); err != nil || !slices.Equal(got, p.stale) {
		t.Errorf("stale = %v, %v", got, err)
	}
	if got, err := s.Sweep(t.Context()); err != nil || !slices.Equal(got, p.swept) {
		t.Errorf("swept = %v, %v", got, err)
	}
	if got, err := s.Remaining(t.Context(), p.swept); err != nil || !slices.Equal(got, p.remaining) {
		t.Errorf("remaining = %v, %v", got, err)
	}
	h := p.hosts[0]
	if h.Now == nil || h.Wait == nil || time.Since(h.Now()) > time.Minute {
		t.Fatal("the host has no clock or wait")
	}
	if err := h.Wait(t.Context(), time.Millisecond); err != nil {
		t.Errorf("a wait = %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := h.Wait(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("a wait whose context ended = %v", err)
	}
	p.err = errors.New("refused")
	if _, err := s.Remaining(t.Context(), nil); !errors.Is(err, p.err) {
		t.Errorf("a readback that failed = %v", err)
	}
}
