//go:build !labcoverage

package cli

import (
	"context"

	"github.com/spf13/cobra"
)

func startControllerCoverage(context.Context) (func(), error) { return func() {}, nil }

func addControllerCoverageCommand(*cobra.Command) {}

func startRunnerCoverage(context.Context) (func(), error) { return func() {}, nil }

func addRunnerCoverageCommand(*cobra.Command) {}
