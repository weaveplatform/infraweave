package schedule

import (
	"context"
	"slices"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// The memory store keeps drift detection configurations by stack, failing
// every call with detErr when set, an advance with advanceErr and a
// recorded fire or run with firedErr.

func (m *memory) CreateDetection(_ context.Context, d Detection) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.detErr != nil {
		return m.detErr
	}
	if _, ok := m.dets[d.Stack]; ok {
		return ErrDetectionExists
	}
	m.dets[d.Stack] = d
	return nil
}

func (m *memory) WriteDetection(_ context.Context, d Detection) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.detErr != nil {
		return m.detErr
	}
	d.FiredAt = nil
	m.dets[d.Stack] = d
	return nil
}

func (m *memory) GetDetection(_ context.Context, acct kernel.AccountID, stack kernel.ULID, _ bool) (Detection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.detErr != nil {
		return Detection{}, m.detErr
	}
	d, ok := m.dets[stack]
	if !ok || d.Account != acct {
		return Detection{}, ErrNotFound
	}
	return d, nil
}

func (m *memory) DeleteDetection(_ context.Context, _ kernel.AccountID, stack kernel.ULID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.detErr != nil {
		return m.detErr
	}
	delete(m.dets, stack)
	return nil
}

func (m *memory) DetectionsOf(_ context.Context, acct kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]Detection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.detErr != nil {
		return nil, m.detErr
	}
	out := map[kernel.ULID]Detection{}
	for stack, d := range m.dets {
		if d.Account == acct && slices.Contains(stacks, stack) {
			out[stack] = d
		}
	}
	return out, nil
}

func (m *memory) DueDetections(_ context.Context, now time.Time, limit int) ([]Detection, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.detErr != nil {
		return nil, m.detErr
	}
	var out []Detection
	for _, d := range m.dets {
		if d.NextFire != nil && !d.NextFire.After(now) {
			out = append(out, d)
		}
	}
	slices.SortFunc(out, func(a, b Detection) int { return a.NextFire.Compare(*b.NextFire) })
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (m *memory) AdvanceDetections(_ context.Context, next []Next) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.advanceErr != nil {
		return m.advanceErr
	}
	for _, n := range next {
		d := m.dets[n.ID]
		d.NextFire = n.At
		m.dets[n.ID] = d
	}
	return nil
}

func (m *memory) DetectionFired(_ context.Context, _ kernel.AccountID, stack kernel.ULID, at time.Time, run *kernel.ULID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.firedErr != nil {
		return m.firedErr
	}
	d := m.dets[stack]
	d.FiredAt = &at
	if run != nil {
		d.Run = run
	}
	m.dets[stack] = d
	return nil
}

func (m *memory) DetectionRun(_ context.Context, _ kernel.AccountID, stack, run kernel.ULID) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.firedErr != nil {
		return m.firedErr
	}
	d := m.dets[stack]
	d.Run = &run
	m.dets[stack] = d
	return nil
}

// states answers every stack in state, or fails with err.
type states struct {
	state kernel.StackState
	err   error
}

func (s *states) PolicySnapshot(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.PolicySnapshot, error) {
	return stacksapi.PolicySnapshot{State: s.state}, s.err
}

// ends answers the runs in busy as not ended, or fails with err.
type ends struct {
	busy map[kernel.ULID]bool
	err  error
}

func (e *ends) NotEnded(_ context.Context, _ kernel.AccountID, runs []kernel.ULID) ([]kernel.ULID, error) {
	if e.err != nil {
		return nil, e.err
	}
	var out []kernel.ULID
	for _, id := range runs {
		if e.busy[id] {
			out = append(out, id)
		}
	}
	return out, nil
}
