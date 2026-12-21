package githubapp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// frozenHook accepts every PATCH and keeps reporting the configuration it
// started with.
type frozenHook struct{ hookFixture }

func (f *frozenHook) Patch(_ context.Context, v HookConfig) error {
	f.patches = append(f.patches, v)
	return nil
}

func TestUnitAppHookLeaseRefusesWhatItCannotRestore(t *testing.T) {
	shortReadback(t)
	dir := t.TempDir()
	cases := map[string]struct {
		client AppHooks
		target string
	}{
		"unreadable hook":        {&hookFixture{current: parkedHook, getErr: true}, temporaryHook},
		"invalid target":         {&hookFixture{current: parkedHook}, "http://temporary.example.com/hook"},
		"unverifiable temporary": {&frozenHook{hookFixture{current: parkedHook}}, temporaryHook},
	}
	for name, tc := range cases {
		_, err := LeaseHook(t.Context(), tc.client, readyKey(), readyKey().Readiness, parkedHook, tc.target, filepath.Join(dir, name))
		if !errors.Is(err, ErrHook) || strings.Contains(err.Error(), "private-native-response") {
			t.Errorf("%s: LeaseHook = %v", name, err)
		}
	}
}

func TestUnitAppHookRestoreFailsWithoutVerifiedRestoration(t *testing.T) {
	shortReadback(t)
	path := filepath.Join(t.TempDir(), "journal")
	f := &hookFixture{current: parkedHook}
	l, err := LeaseHook(t.Context(), f, readyKey(), readyKey().Readiness, parkedHook, temporaryHook, path)
	if err != nil {
		t.Fatal(err)
	}
	f.identity = "v1:another"
	if err := l.Restore(t.Context()); !errors.Is(err, ErrHook) {
		t.Errorf("Restore as another App = %v", err)
	}
	f.identity, f.getErr = "", true
	if err := l.Restore(t.Context()); !errors.Is(err, ErrHook) {
		t.Errorf("Restore of an unreadable hook = %v", err)
	}
	frozen := &frozenHook{hookFixture{current: l.target}}
	l.client = frozen
	if err := l.Restore(t.Context()); !errors.Is(err, ErrHook) || len(frozen.patches) != 1 {
		t.Errorf("Restore that GitHub did not apply = %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Error("an unverified restore removed its journal")
	}
}

func TestUnitAppHookRestoreFailsWhenItCannotRemoveTheJournal(t *testing.T) {
	path := filepath.Join(t.TempDir(), "journal")
	f := &hookFixture{current: parkedHook}
	l, err := LeaseHook(t.Context(), f, readyKey(), readyKey().Readiness, parkedHook, temporaryHook, path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "kept"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := l.Restore(t.Context()); !errors.Is(err, ErrHook) || !strings.Contains(err.Error(), "remove cleanup journal") {
		t.Errorf("Restore that could not remove its journal = %v", err)
	}
	if f.current != parkedHook {
		t.Errorf("Restore left the hook at %+v", f.current)
	}
}

func TestUnitAppHookJournalMustBeAPrivateRegularFileOfOneDocument(t *testing.T) {
	f := &hookFixture{current: parkedHook}
	if err := RestoreHook(t.Context(), f, filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Errorf("a missing journal = %v", err)
	}
	dir := t.TempDir()
	if err := RestoreHook(t.Context(), f, dir); !errors.Is(err, ErrHook) {
		t.Errorf("a directory journal = %v", err)
	}
	valid := fmt.Sprintf(`{"identity":%q,"original":{"url":%q,"content_type":"form","insecure_ssl":"0"},"target":{"url":%q,"content_type":"json","insecure_ssl":"0"}}`,
		readyKey().Readiness, parkedHook.URL, temporaryHook)
	for name, body := range map[string]string{
		"tail":    valid + "\n{}",
		"unknown": `{"identity":"x","secret":"y"}`,
		"large":   strings.Repeat(" ", 4097) + valid,
	} {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := RestoreHook(t.Context(), f, path); !errors.Is(err, ErrHook) {
			t.Errorf("%s journal = %v", name, err)
		}
	}
	if runtime.GOOS != "windows" {
		shared := filepath.Join(dir, "shared")
		if err := os.WriteFile(shared, []byte(valid), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(shared, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := RestoreHook(t.Context(), f, shared); !errors.Is(err, ErrHook) || len(f.patches) != 0 {
			t.Errorf("a journal others may read = %v", err)
		}
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestUnitAppSetupRefusesABadKeyAndAFailedReport(t *testing.T) {
	encoded := syntheticKey(t)
	if err := WriteAppSetup(filepath.Join(t.TempDir(), "s"), "0", encoded, failingWriter{}); !errors.Is(err, ErrAppKey) {
		t.Errorf("WriteAppSetup of App 0 = %v", err)
	}
	if err := WriteAppSetup(filepath.Join(t.TempDir(), "s"), "42", encoded, failingWriter{}); !errors.Is(err, ErrHook) {
		t.Errorf("WriteAppSetup to a failed writer = %v", err)
	}
	if got := readyKey().String(); got != "[lab App signing key]" {
		t.Errorf("String = %q", got)
	}
}
