package githubapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/private"
	"github.com/weaveplatform/infraweave/test/deps"
)

// ErrHook is deliberately independent of provider response bodies or credentials.
var ErrHook = errors.New("vcs lab: GitHub App hook lifecycle failed")

// readbackWindow is how long a readback of a PATCHed configuration reads
// again while GitHub still serves another: GitHub's read can lag its
// write, so one stale read would fail a change that took effect. It fits
// within Restore's 30 seconds beside the reads and PATCH before it.
var readbackWindow = 10 * time.Second

// HookConfig contains precisely the plaintext properties returned by GitHub
// that the lab may change and restore. It cannot serialize a masked secret.
type HookConfig struct {
	URL         string `json:"url"`
	ContentType string `json:"content_type"` //nolint:tagliatelle // GitHub's native field name.
	InsecureSSL string `json:"insecure_ssl"` //nolint:tagliatelle // GitHub's native field name.
}

// AppHooks is an App-JWT-authenticated configuration client. It must omit the
// secret member entirely on every PATCH, including restore.
type AppHooks interface {
	Identity() string
	Get(context.Context) (HookConfig, error)
	Patch(context.Context, HookConfig) error
}

// errUnread stands for a failed read in a readback's error, which never
// carries GitHub's response.
var errUnread = errors.New("the hook did not read")

// differ names the properties of h that differ from want, never their
// values.
func (h HookConfig) differ(want HookConfig) error {
	var names []string
	for _, p := range []struct {
		name      string
		got, want string
	}{{"url", h.URL, want.URL}, {"content_type", h.ContentType, want.ContentType}, {"insecure_ssl", h.InsecureSSL, want.InsecureSSL}} {
		if p.got != p.want {
			names = append(names, p.name)
		}
	}
	return fmt.Errorf("%s differ", strings.Join(names, ", "))
}

// readBack reads the hook until it serves want or readbackWindow passes,
// and then names the last read's failure or the properties that still
// differ.
func readBack(ctx context.Context, client AppHooks, want HookConfig) error {
	ctx, cancel := context.WithTimeout(ctx, readbackWindow)
	defer cancel()
	var last error
	err := deps.Eventually(ctx, "the App's hook configuration", func(ctx context.Context) (bool, error) {
		got, err := client.Get(ctx)
		switch {
		case err != nil:
			last = errUnread
		case got != want:
			last = got.differ(want)
		default:
			return true, nil
		}
		return false, nil
	})
	if err != nil && last != nil {
		return last
	}
	return err //nolint:wrapcheck // Eventually names what it waited for
}

func (h HookConfig) valid() bool {
	u, err := url.Parse(h.URL)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == "" &&
		(h.ContentType == "json" || h.ContentType == "form") && h.InsecureSSL == "0"
}

// ParkingConfig is the dedicated App's explicitly attested baseline. It is
// operator configuration, never inferred from an arbitrary current destination.
func ParkingConfig(destination string) (HookConfig, error) {
	h := HookConfig{URL: destination, ContentType: "json", InsecureSSL: "0"}
	if !h.valid() {
		return HookConfig{}, fmt.Errorf("%w: invalid parked App configuration", ErrHook)
	}
	return h, nil
}

// HookLease points one already-active dedicated App at a scenario's integration.
// Journal is private and created before the first PATCH. Readiness attests the
// maintainer configured the derived secret; a signed delivery tests that fact.
type HookLease struct {
	client   AppHooks
	original HookConfig
	target   HookConfig
	journal  string
	identity string
}

type hookJournal struct {
	Identity string     `json:"identity"`
	Original HookConfig `json:"original"`
	Target   HookConfig `json:"target"`
}

// LeaseHook preserves GitHub's existing secret. It refuses an unknown setup
// before mutation, and restores even when PATCH's response is lost after effect.
func LeaseHook(ctx context.Context, client AppHooks, key AppKey, readiness string, expected HookConfig, target, journal string) (*HookLease, error) {
	if key.secret == "" || readiness == "" || readiness != key.Readiness || client.Identity() != key.Readiness {
		return nil, fmt.Errorf("%w: App signing-key setup is not ready", ErrHook)
	}
	original, err := client.Get(ctx)
	if err != nil || !original.valid() || !expected.valid() || original != expected {
		return nil, fmt.Errorf("%w: read restorable App configuration", ErrHook)
	}
	next := HookConfig{URL: target, ContentType: "json", InsecureSSL: "0"}
	if !next.valid() {
		return nil, fmt.Errorf("%w: invalid temporary destination", ErrHook)
	}
	lease := &HookLease{client: client, original: original, target: next, journal: journal, identity: key.Readiness}
	data, err := json.Marshal(hookJournal{Identity: key.Readiness, Original: original, Target: next})
	if err != nil {
		return nil, fmt.Errorf("%w: encode cleanup journal", ErrHook)
	}
	f, err := os.OpenFile(journal, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("%w: create cleanup journal", ErrHook)
	}
	if err := private.Restrict(journal); err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("%w: restrict cleanup journal", ErrHook)
	}
	_, writeErr := f.Write(data)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return nil, fmt.Errorf("%w: write cleanup journal", ErrHook)
	}
	if err := client.Patch(ctx, next); err != nil {
		return nil, errors.Join(fmt.Errorf("%w: point App webhook", ErrHook), lease.Restore(ctx))
	}
	if err := readBack(ctx, client, next); err != nil {
		return nil, errors.Join(fmt.Errorf("%w: verify temporary configuration: %w", ErrHook, err), lease.Restore(ctx))
	}
	return lease, nil
}

// Restore uses fresh time for cleanup after cancellation, verifies every changed
// property, and removes the journal only after confirmed success. GitHub's
// permanent App hook returns to its parked baseline; it is never deleted.
func (l *HookLease) Restore(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	if l.identity == "" || l.client.Identity() != l.identity {
		return fmt.Errorf("%w: cleanup App identity changed", ErrHook)
	}
	current, err := l.client.Get(ctx)
	if err != nil {
		return fmt.Errorf("%w: read current cleanup owner", ErrHook)
	}
	if current != l.target && current != l.original {
		return fmt.Errorf("%w: current hook belongs to another session", ErrHook)
	}
	// GET followed by PATCH is not a native compare-and-swap. Workflow and
	// scenario serialization prevent other lab owners; this check prevents a
	// stale journal from knowingly replacing somebody else's configuration.
	if current != l.original {
		if err := l.client.Patch(ctx, l.original); err != nil {
			return fmt.Errorf("%w: restore App configuration", ErrHook)
		}
	}
	if err := readBack(ctx, l.client, l.original); err != nil {
		return fmt.Errorf("%w: verify restored App configuration: %w", ErrHook, err)
	}
	if err := os.Remove(l.journal); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: remove cleanup journal", ErrHook)
	}
	return nil
}

// RestoreHook resumes cleanup from a private journal left by a failed scenario.
func RestoreHook(ctx context.Context, client AppHooks, journal string) error {
	info, err := os.Lstat(journal)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 {
		return fmt.Errorf("%w: invalid cleanup journal", ErrHook)
	}
	if err := private.Check(journal); err != nil {
		return fmt.Errorf("%w: shared cleanup journal", ErrHook)
	}
	data, err := os.ReadFile(journal) //nolint:forbidigo // runs from infraweave-lab without a test; reads the run's hook journal, outside the module
	if err != nil {
		return fmt.Errorf("%w: read cleanup journal", ErrHook)
	}
	var config hookJournal
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&config) != nil || config.Identity == "" || config.Identity != client.Identity() || !config.Original.valid() || !config.Target.valid() {
		return fmt.Errorf("%w: read cleanup journal", ErrHook)
	}
	var tail any
	if decoder.Decode(&tail) != io.EOF {
		return fmt.Errorf("%w: invalid cleanup journal tail", ErrHook)
	}
	return (&HookLease{client: client, original: config.Original, target: config.Target, journal: journal, identity: config.Identity}).Restore(ctx)
}

// Park points the App's hook at parked and reads it back, failing with
// ErrHook unless the live configuration is parked. It sends no secret, as
// every AppHooks Patch.
func Park(ctx context.Context, client AppHooks, parked HookConfig) error {
	if !parked.valid() {
		return fmt.Errorf("%w: invalid parked App configuration", ErrHook)
	}
	if err := client.Patch(ctx, parked); err != nil {
		return err
	}
	live, err := client.Get(ctx)
	if err != nil {
		return err
	}
	if live != parked {
		return fmt.Errorf("%w: the App's live hook still differs from its parked configuration", ErrHook)
	}
	return nil
}
