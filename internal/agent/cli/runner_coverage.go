//go:build labcoverage

package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
)

const (
	coverageReady    = "infraweave-lab-coverage-ready"
	coverageReleased = "infraweave-lab-coverage-released"
	coverageWait     = 2 * time.Minute
)

func startRunnerCoverage(ctx context.Context) (func(), error) {
	return startCoverageSocket(ctx, processCoverageDir)
}

func addRunnerCoverageCommand(parent *cobra.Command) {
	parent.AddCommand(&cobra.Command{
		Use:    "lab-coverage hold|capture|release",
		Hidden: true,
		Args:   cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		ValidArgs: []string{
			"hold", "capture", "release",
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx := cmd.Context()
			switch args[0] {
			case "hold":
				if err := writeCoverageMarker(coverageReady); err != nil {
					return err
				}
				return waitCoverageMarker(ctx, coverageReleased)
			case "capture":
				if err := waitCoverageMarker(ctx, coverageReady); err != nil {
					return err
				}
				return copyProcessCoverage(ctx, processCoverageDir, cmd.OutOrStdout())
			default:
				return writeCoverageMarker(coverageReleased)
			}
		},
	})
}

func writeCoverageMarker(name string) error {
	if err := os.WriteFile(filepath.Join(processCoverageDir, name), nil, 0o600); err != nil {
		return fmt.Errorf("write a runner coverage marker: %w", err)
	}
	return nil
}

func waitCoverageMarker(ctx context.Context, name string) error {
	ctx, cancel := context.WithTimeout(ctx, coverageWait)
	defer cancel()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	path := filepath.Join(processCoverageDir, name)
	for {
		if _, err := os.Stat(path); err == nil {
			return nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("read a runner coverage marker: %w", err)
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for the runner coverage marker: %w", context.Cause(ctx))
		case <-tick.C:
		}
	}
}
