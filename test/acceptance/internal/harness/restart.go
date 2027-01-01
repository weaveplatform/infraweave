package harness

import (
	"context"
	"errors"
	"strings"
)

// RestartWithout replaces the scenario's first two servers, A and B, with
// two that switch off features, a comma-separated list.
func (w *World) RestartWithout(ctx context.Context, features string) error {
	var err error
	for _, server := range w.Servers[:2] {
		err = errors.Join(err, server.Stop(ctx))
	}
	if err != nil {
		return err
	}
	disabled := []string{}
	for feature := range strings.SplitSeq(features, ",") {
		if feature = strings.TrimSpace(feature); feature != "" {
			disabled = append(disabled, feature)
		}
	}
	w.Settings["features"] = map[string]any{"disabled": disabled}
	stopped := len(w.Servers)
	for range 2 {
		if _, err := w.StartServer(ctx, nil); err != nil {
			return err
		}
	}
	w.Servers[0], w.Servers[stopped] = w.Servers[stopped], w.Servers[0]
	w.Servers[1], w.Servers[stopped+1] = w.Servers[stopped+1], w.Servers[1]
	return nil
}
