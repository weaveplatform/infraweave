package tunnel

import (
	"fmt"
	"runtime"
	"time"

	"github.com/spf13/cobra"
)

// Settings are the tunnel commands' settings, the tunnel section of
// infraweave-lab's configuration.
type Settings struct {
	// Destination is the new file tunnel install writes cloudflared to.
	Destination string `mapstructure:"destination"`
	// Binary is the cloudflared tunnel run starts.
	Binary string `mapstructure:"binary"`
	// Origin is the local http origin the tunnel forwards to.
	Origin string `mapstructure:"origin"`
	// SessionDirectory is the fresh private directory of one session.
	SessionDirectory string `mapstructure:"session-directory"`
	// Wait is how long tunnel url waits for the tunnel to open; 0 checks
	// once.
	Wait time.Duration `mapstructure:"wait"`
}

// NewCommand returns the tunnel command and its install, run, url and stop
// subcommands; load reads their settings and tool fetches cloudflared.
func NewCommand(load func(*cobra.Command) (Settings, error), tool Tool) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tunnel",
		Short: "Install, run, read and stop the VCS lab's account-free quick tunnel",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	install := &cobra.Command{
		Use:   "install",
		Short: "Install the checksum-pinned Linux cloudflared as a new file",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			return Install(cmd.Context(), tool, runtime.GOOS, runtime.GOARCH, s.Destination)
		},
	}
	install.Flags().String("destination", "", "new file for the verified executable")
	run := &cobra.Command{
		Use:   "run",
		Short: "Run one quick tunnel in a fresh session directory until it is stopped",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			for _, required := range []struct{ flag, value string }{
				{"binary", s.Binary}, {"origin", s.Origin}, {"session-directory", s.SessionDirectory},
			} {
				if required.value == "" {
					return fmt.Errorf("%w: --%s is required", ErrTunnel, required.flag)
				}
			}
			process, err := Process(cmd.Context(), s.Binary, s.Origin, s.SessionDirectory)
			if err != nil {
				return err
			}
			return Run(cmd.Context(), process, s.SessionDirectory)
		},
	}
	run.Flags().String("binary", "", "checksum-verified cloudflared executable")
	run.Flags().String("origin", "", "local webhook ingress origin, http://127.0.0.1:<port>")
	url := &cobra.Command{
		Use:   "url",
		Short: "Wait for the session's tunnel to open and print its URL",
		Long: "url waits up to --wait for the session's tunnel to open and prints its URL; a\n" +
			"--wait of 0 checks once. It fails, naming the bound, when the tunnel does not\n" +
			"open within " + OpenBound.String() + " or within the wait.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.SessionDirectory == "" {
				return fmt.Errorf("%w: --session-directory is required", ErrTunnel)
			}
			value, err := URL(cmd.Context(), s.SessionDirectory, s.Wait)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), value)
			return err //nolint:wrapcheck // a write to the caller's writer
		},
	}
	stop := &cobra.Command{
		Use:   "stop",
		Short: "Stop the session's tunnel and verify how it ended",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := session(cmd, load)
			if err != nil {
				return err
			}
			return Stop(cmd.Context(), s)
		},
	}
	url.Flags().Duration("wait", DefaultWait, "how long to wait for the tunnel to open; 0 checks once")
	for _, c := range []*cobra.Command{run, url, stop} {
		c.Flags().String("session-directory", "", "private directory of the tunnel session")
	}
	cmd.AddCommand(install, run, url, stop)
	return cmd
}

func session(cmd *cobra.Command, load func(*cobra.Command) (Settings, error)) (string, error) {
	s, err := load(cmd)
	if err != nil {
		return "", err
	}
	if s.SessionDirectory == "" {
		return "", fmt.Errorf("%w: --session-directory is required", ErrTunnel)
	}
	return s.SessionDirectory, nil
}
