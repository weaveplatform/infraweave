//go:build labcoverage

package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/platform/labcoverage"
)

const (
	processCoverageDir = "/tmp"
	coverageSocket     = "infraweave-lab-coverage.sock"
)

var errCoverageSocket = errors.New("the coverage socket path is in use")

// startControllerCoverage exposes counters only to a process inside the
// controller's container. The lab enters that container through Kubernetes exec.
func startControllerCoverage(ctx context.Context) (func(), error) {
	if os.Getenv("GOCOVERDIR") == "" {
		return func() {}, nil
	}
	return startCoverageSocket(ctx, processCoverageDir)
}

func startCoverageSocket(ctx context.Context, dir string) (func(), error) {
	socket := filepath.Join(dir, coverageSocket)
	if info, err := os.Lstat(socket); err == nil && info.Mode()&os.ModeSocket != 0 {
		// The pod can restart with its emptyDir intact after an abrupt exit.
		if err := os.Remove(socket); err != nil {
			return nil, fmt.Errorf("remove the stopped controller's coverage socket: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, errCoverageSocket
	}
	cfg := net.ListenConfig{}
	listener, err := cfg.Listen(ctx, "unix", socket)
	if err != nil {
		return nil, fmt.Errorf("listen for controller coverage: %w", err)
	}
	if err := os.Chmod(socket, 0o600); err != nil {
		_ = listener.Close()
		return nil, fmt.Errorf("protect controller coverage socket: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	go serveControllerCoverage(listener, dir)
	return func() {
		stop()
		_ = listener.Close()
	}, nil
}

func serveControllerCoverage(listener net.Listener, dir string) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		if conn.SetWriteDeadline(time.Now().Add(30*time.Second)) == nil {
			// A partial archive is rejected by the lab's coverage receiver.
			_ = labcoverage.Write(conn, dir)
		}
		_ = conn.Close()
	}
}

func addControllerCoverageCommand(parent *cobra.Command) {
	parent.AddCommand(&cobra.Command{
		Use:    "lab-coverage",
		Args:   cobra.NoArgs,
		Hidden: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if os.Getenv("GOCOVERDIR") == "" {
				return errCoverageDisabled
			}
			return copyProcessCoverage(cmd.Context(), processCoverageDir, cmd.OutOrStdout())
		},
	})
}

var errCoverageDisabled = errors.New("controller coverage is disabled")

func copyProcessCoverage(ctx context.Context, dir string, out io.Writer) error {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", filepath.Join(dir, coverageSocket))
	if err != nil {
		return fmt.Errorf("connect to process coverage: %w", err)
	}
	defer func() { _ = conn.Close() }()
	if err := conn.SetReadDeadline(time.Now().Add(30 * time.Second)); err != nil {
		return fmt.Errorf("bound process coverage read: %w", err)
	}
	if _, err := io.Copy(out, conn); err != nil {
		return fmt.Errorf("copy process coverage: %w", err)
	}
	return nil
}
