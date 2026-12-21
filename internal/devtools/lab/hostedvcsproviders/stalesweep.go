package hostedvcsproviders

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Reapable is a hosted provider whose stale run repositories the
// scheduled reaper sweeps outside any run, so that what a run left is
// deleted even when no later run of the provider starts.
type Reapable interface {
	Provider
	// SweepVariables are the variables Sweep, Stale and SweptRemaining
	// read, a subset of the spec's prerequisites: the sweep needs no App
	// or project the root alone reads.
	SweepVariables() []string
	// Stale lists the names Sweep deletes at h.Now, deleting nothing.
	Stale(ctx context.Context, h Host) ([]string, error)
	// SweptRemaining reads back names a Sweep deleted through ReadBack,
	// deleting again each that still answers and reporting it.
	SweptRemaining(ctx context.Context, h Host, names []string) (Remaining, error)
}

// StaleSweep is one Reapable provider's sweep through a host, in the
// shape the reaper runs it.
type StaleSweep struct {
	provider Reapable
	host     Host
}

// StaleSweeps are the sweeps of the registry's providers, each in the
// form a run reaches without a container on the runner, that are
// Reapable, in registration order, through h. A host without a clock
// reads time.Now, and one without a wait waits on a timer.
func (r *Registry) StaleSweeps(h Host) []StaleSweep {
	if h.Now == nil {
		h.Now = time.Now
	}
	if h.Wait == nil {
		h.Wait = timerWait
	}
	var out []StaleSweep
	for _, p := range r.providers {
		if reapable, ok := attachedForm(p).(Reapable); ok {
			out = append(out, StaleSweep{provider: reapable, host: h})
		}
	}
	return out
}

func timerWait(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return fmt.Errorf("%w: %w", ErrAPI, context.Cause(ctx))
	case <-t.C:
		return nil
	}
}

// Provider names the provider as its @version-control-provider: tag does.
func (s StaleSweep) Provider() string { return s.provider.Spec().Name }

// Unset names the sweep's variables that the host's environment leaves
// unset or blank.
func (s StaleSweep) Unset() []string {
	var out []string
	for _, v := range s.provider.SweepVariables() {
		if strings.TrimSpace(s.host.Getenv(v)) == "" {
			out = append(out, v)
		}
	}
	return out
}

// Secrets are the values, by variable, of the sweep's variables that the
// spec keeps as secrets, which no record may show.
func (s StaleSweep) Secrets() map[string]string {
	out := map[string]string{}
	for _, p := range s.provider.Spec().Prerequisites {
		if p.Secret && slices.Contains(s.provider.SweepVariables(), p.Env) {
			if v := s.host.Getenv(p.Env); v != "" {
				out[p.Env] = v
			}
		}
	}
	return out
}

// Stale lists what Sweep would delete now, deleting nothing.
func (s StaleSweep) Stale(ctx context.Context) ([]string, error) {
	return s.provider.Stale(ctx, s.host) //nolint:wrapcheck // the provider names its call
}

// Sweep deletes the provider's stale run repositories and returns their
// names, those deleted before an error included.
func (s StaleSweep) Sweep(ctx context.Context) ([]string, error) {
	return s.provider.Sweep(ctx, s.host) //nolint:wrapcheck // the provider names its call
}

// Remaining reads back names a Sweep deleted and returns those that still
// answered, each of which the readback deleted again.
func (s StaleSweep) Remaining(ctx context.Context, names []string) ([]string, error) {
	got, err := s.provider.SweptRemaining(ctx, s.host, names)
	return got.Repositories, err //nolint:wrapcheck // the provider names its call
}
