package githubapp

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// laggingHook applies every PATCH but serves the configuration it
// replaced to the next stale reads, as a GitHub read that lags its
// write does.
type laggingHook struct {
	hookFixture
	lag, staleLeft int
	replaced       HookConfig
}

func (f *laggingHook) Patch(ctx context.Context, v HookConfig) error {
	f.replaced, f.staleLeft = f.current, f.lag
	return f.hookFixture.Patch(ctx, v)
}

func (f *laggingHook) Get(ctx context.Context) (HookConfig, error) {
	if f.staleLeft > 0 {
		f.staleLeft--
		return f.replaced, nil
	}
	return f.hookFixture.Get(ctx)
}

// shortReadback bounds the test's readbacks, so a configuration that never
// reads back fails within the test's time.
func shortReadback(t *testing.T) {
	t.Helper()
	window := readbackWindow
	readbackWindow = 300 * time.Millisecond
	t.Cleanup(func() { readbackWindow = window })
}

func TestUnitAppHookLeaseAndRestoreReadBackALaggingConfiguration(t *testing.T) {
	f := &laggingHook{hookFixture: hookFixture{current: parkedHook}, lag: 2}
	l, err := LeaseHook(t.Context(), f, readyKey(), readyKey().Readiness, parkedHook, temporaryHook, filepath.Join(t.TempDir(), "journal"))
	if err != nil {
		t.Fatalf("a lease whose temporary configuration reads back late = %v", err)
	}
	if err := l.Restore(t.Context()); err != nil {
		t.Fatalf("a restore whose parked configuration reads back late = %v", err)
	}
	if f.current != parkedHook || len(f.patches) != 2 {
		t.Errorf("the hook is %+v after %d patches; want parked after the lease's and the restore's", f.current, len(f.patches))
	}
}

func TestUnitAppHookRestoreNamesWhatNeverReadBack(t *testing.T) {
	shortReadback(t)
	path := filepath.Join(t.TempDir(), "journal")
	l, err := LeaseHook(t.Context(), &hookFixture{current: parkedHook}, readyKey(), readyKey().Readiness, parkedHook, temporaryHook, path)
	if err != nil {
		t.Fatal(err)
	}
	l.client = &frozenHook{hookFixture{current: l.target}}
	err = l.Restore(t.Context())
	if !errors.Is(err, ErrHook) || !strings.Contains(err.Error(), "verify restored App configuration") ||
		!strings.Contains(err.Error(), "url, content_type differ") || strings.Contains(err.Error(), "example.com") {
		t.Errorf("a restore GitHub never serves = %v; want the differing properties named, not their values", err)
	}
	l.client = &unreadAfterPatch{hookFixture: hookFixture{current: l.target}}
	err = l.Restore(t.Context())
	if !errors.Is(err, ErrHook) || !strings.Contains(err.Error(), "the hook did not read") || strings.Contains(err.Error(), "private-native-response") {
		t.Errorf("a restore whose readback never reads = %v; want the failed read named without GitHub's response", err)
	}
}

// unreadAfterPatch reads until its first PATCH and fails every read after.
type unreadAfterPatch struct{ hookFixture }

func (f *unreadAfterPatch) Patch(ctx context.Context, v HookConfig) error {
	f.getErr = true
	return f.hookFixture.Patch(ctx, v)
}
