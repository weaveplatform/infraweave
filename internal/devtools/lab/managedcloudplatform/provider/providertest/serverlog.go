package providertest

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// ServerLogSubject is a provider with a hosting deployment its cloud
// holds, and how to stage that deployment's server log.
type ServerLogSubject struct {
	Provider   provider.Provider
	Deployment provider.Deployment
	// Whole reports whether the last read asked the cloud for every entry
	// since since, and not for start lines alone.
	Whole func(since time.Time) bool
	// Arrange stages the log as holding ServerStartLine and then
	// OtherServerStartLine, or, when refused, the cloud refusing to read
	// it.
	Arrange func(t *testing.T, refused bool)
}

// The start lines ServerLogSubject's Arrange stages, as two server
// processes write them.
const (
	ServerStartLine = `{"time":"2026-12-17T09:00:00Z","level":"INFO","msg":"server starting",` +
		`"commit":"0123456789abcdef0123456789abcdef01234567","fips140":"only","fips140_module":"v1.0.0"}`
	OtherServerStartLine = `{"time":"2026-12-17T09:00:05Z","level":"INFO","msg":"server starting",` +
		`"commit":"0123456789abcdef0123456789abcdef01234567","fips140":"on","fips140_module":"v1.0.0"}`
)

// RunServerLog holds s to the server log contract: the staged start
// lines are read back, each a line decoding to what the server wrote, in
// the order written; a cloud that refuses is ErrUnavailable; and the
// zero Deployment, which names no server, is refused.
func RunServerLog(t *testing.T, s ServerLogSubject) {
	t.Helper()
	s.Arrange(t, false)
	r, err := s.Provider.ServerLog(t.Context(), s.Deployment, time.Time{})
	if err != nil {
		t.Fatalf("ServerLog = %v", err)
	}
	raw, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil {
		t.Fatal(err)
	}
	var started []map[string]any
	for line := range bytes.Lines(raw) {
		var entry map[string]any
		if json.Unmarshal(line, &entry) == nil && entry["msg"] == provider.ServerStartMessage {
			started = append(started, entry)
		}
	}
	want := make([]map[string]any, 0, 2)
	for _, line := range []string{ServerStartLine, OtherServerStartLine} {
		var entry map[string]any
		if err := json.Unmarshal([]byte(line), &entry); err != nil {
			t.Fatal(err)
		}
		want = append(want, entry)
	}
	if len(started) != len(want) {
		t.Fatalf("ServerLog read %d start lines from %q, want %d", len(started), raw, len(want))
	}
	for i := range want {
		for _, key := range []string{"time", "commit", "fips140", "fips140_module"} {
			if started[i][key] != want[i][key] {
				t.Errorf("start line %d has %s %v, want %v", i+1, key, started[i][key], want[i][key])
			}
		}
	}
	since := time.Date(2026, 12, 17, 8, 59, 0, 0, time.UTC)
	r, err = s.Provider.ServerLog(t.Context(), s.Deployment, since)
	if err != nil {
		t.Fatalf("ServerLog since %s = %v", since, err)
	}
	whole, err := io.ReadAll(r)
	_ = r.Close()
	if err != nil || !bytes.Equal(whole, raw) || !s.Whole(since) {
		t.Errorf("ServerLog since %s = %q, %v; want every entry asked for", since, whole, err)
	}
	s.Arrange(t, true)
	if _, err := s.Provider.ServerLog(t.Context(), s.Deployment, time.Time{}); !errors.Is(err, provider.ErrUnavailable) {
		t.Errorf("ServerLog of a refusing cloud = %v, want ErrUnavailable", err)
	}
	if _, err := s.Provider.ServerLog(t.Context(), provider.Deployment{}, time.Time{}); err == nil {
		t.Error("ServerLog of the zero Deployment passes")
	}
}
