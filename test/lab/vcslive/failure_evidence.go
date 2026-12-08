package vcslive

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The files WriteFailureEvidence leaves beside a failed scenario's evidence.
const (
	DeliveriesFile     = "listener-deliveries.json"
	HookEventsFile     = "gitlab-hook-events.json"
	SidekiqMetricsFile = "sidekiq-metrics.json"
)

const evidenceBound = 30 * time.Second

// HookEventLog is one repository hook with its recent events. A GitLab that
// cannot answer for a hook leaves Error instead of the events, so one hook's
// failure does not hide the others.
type HookEventLog struct {
	ID     int64            `json:"id"`
	URL    string           `json:"url"`
	Events []map[string]any `json:"events"`
	Error  string           `json:"error,omitempty"`
}

// eventKeys are the fields of a hook event worth keeping: when GitLab sent
// it, what triggered it and what the listener answered. The request's
// headers and body are left out, since they carry the hook's token and the
// push's payload.
var eventKeys = []string{
	"id", "created_at", "trigger", "url", "response_status", "response_body", "execution_duration", "internal_error_message",
}

// WriteFailureEvidence writes what a failed scenario's reader needs to tell a
// hook GitLab sent late or never from one the listener refused, into dir: the
// listener's deliveries and, for GitLab, the repository hooks' recent events
// and Sidekiq's queue metrics. Each secret is replaced wherever it appears.
// Either of in and n may be nil. Sidekiq's metrics need an administrator's
// token, so they are read with administrator when it is set and with n's token
// otherwise. The files that can be written are written even when another
// fails, and every failure is returned.
func WriteFailureEvidence(ctx context.Context, dir string, in *Ingress, n *Native, administrator string, secrets ...string) error {
	if in == nil && n == nil {
		return nil
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("%w: create evidence directory", ErrHook)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), evidenceBound)
	defer cancel()
	var err error
	write := func(name string, value any, fetchErr error) {
		if fetchErr != nil {
			err = errors.Join(err, fetchErr)
			return
		}
		if value == nil {
			return
		}
		raw, marshalErr := json.MarshalIndent(value, "", "  ")
		if marshalErr != nil {
			err = errors.Join(err, fmt.Errorf("%w: encode %s", ErrHook, name))
			return
		}
		text := string(raw) + "\n"
		for _, secret := range secrets {
			if secret != "" {
				text = strings.ReplaceAll(text, secret, "[redacted]")
			}
		}
		if writeErr := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); writeErr != nil {
			err = errors.Join(err, fmt.Errorf("%w: write %s", ErrHook, name))
		}
	}
	if in != nil {
		deliveries := in.Deliveries()
		if deliveries == nil {
			deliveries = []Delivery{}
		}
		write(DeliveriesFile, deliveries, nil)
	}
	if n != nil && n.Provider == "gitlab" {
		hooks, hookErr := n.GitLabHookEvents(ctx)
		write(HookEventsFile, hooks, hookErr)
		admin := *n
		if administrator != "" {
			admin.token = administrator
		}
		sidekiq, sidekiqErr := admin.GitLabSidekiqMetrics(ctx)
		write(SidekiqMetricsFile, sidekiq, sidekiqErr)
	}
	return err
}

// GitLabHookEvents reads each hook of the repository and its recent events,
// which GitLab keeps for every delivery it attempted.
func (n *Native) GitLabHookEvents(ctx context.Context) ([]HookEventLog, error) {
	var hooks []struct {
		ID  int64  `json:"id"`
		URL string `json:"url"`
	}
	base := n.repoPath() + "/hooks"
	if err := n.send(ctx, http.MethodGet, base, nil, &hooks); err != nil {
		return nil, fmt.Errorf("%w: list GitLab hooks", err)
	}
	out := make([]HookEventLog, 0, len(hooks))
	for _, hook := range hooks {
		entry := HookEventLog{ID: hook.ID, URL: hook.URL, Events: []map[string]any{}}
		var events []map[string]any
		if err := n.send(ctx, http.MethodGet, base+"/"+strconv.FormatInt(hook.ID, 10)+"/events", nil, &events); err != nil {
			entry.Error = err.Error()
		}
		for _, event := range events {
			kept := map[string]any{}
			for _, key := range eventKeys {
				if v, ok := event[key]; ok {
					kept[key] = v
				}
			}
			entry.Events = append(entry.Events, kept)
		}
		out = append(out, entry)
	}
	return out, nil
}

// GitLabSidekiqMetrics reads Sidekiq's queue sizes and latencies, which show
// whether hook deliveries wait in GitLab's queue.
func (n *Native) GitLabSidekiqMetrics(ctx context.Context) (map[string]any, error) {
	var metrics map[string]any
	if err := n.send(ctx, http.MethodGet, "/api/v4/sidekiq/compound_metrics", nil, &metrics); err != nil {
		return nil, fmt.Errorf("%w: read Sidekiq metrics", err)
	}
	return metrics, nil
}
