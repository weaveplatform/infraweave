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
		Short: "Install, run, read and stop the hosted VCS providers' account-free quick tunnel",
		Long: "tunnel runs the hosted VCS providers' webhook path: a cloudflared quick tunnel,\n" +
			"which needs no account, from a public trycloudflare.com URL to the run's local\n" +
			"webhook ingress, so GitHub, Bitbucket Cloud and Azure DevOps can deliver\n" +
			"webhooks to a run on the runner. install writes the pinned cloudflared; run\n" +
			"supervises one tunnel in a session directory until stop; url prints its public\n" +
			"URL. The session directory's files are readable by their owner alone, and\n" +
			"cloudflared's own output never reaches an error or the log.",
		Example: "  infraweave-lab tunnel install --destination \"$RUNNER_TEMP/cloudflared\"\n" +
			"  infraweave-lab tunnel run --binary \"$RUNNER_TEMP/cloudflared\" --origin http://127.0.0.1:8099 --session-directory \"$RUNNER_TEMP/tunnel\" &\n" +
			"  infraweave-lab tunnel url --session-directory \"$RUNNER_TEMP/tunnel\"\n" +
			"  infraweave-lab tunnel stop --session-directory \"$RUNNER_TEMP/tunnel\"",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	install := &cobra.Command{
		Use:   "install",
		Short: "Install the checksum-pinned Linux cloudflared as a new file",
		Long: "install downloads the cloudflared release test/deps pins, verifies its checksum\n" +
			"and writes it to --destination, a new file executable by its owner. It runs on\n" +
			"Linux only, where infraweave-lab's CI runs, and never replaces an existing file.",
		Example: "  infraweave-lab tunnel install --destination \"$RUNNER_TEMP/cloudflared\"",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			return Install(cmd.Context(), tool, runtime.GOOS, runtime.GOARCH, s.Destination)
		},
	}
	install.Flags().String("destination", "", "New file to write the verified cloudflared to.\n"+
		"Values: a path that does not exist yet; an existing file is refused.\n"+
		"Default: none; it is required.\n"+
		"When: once per CI job, before tunnel run.")
	run := &cobra.Command{
		Use:   "run",
		Short: "Run one quick tunnel in a fresh session directory until it is stopped",
		Long: "run starts cloudflared with an empty private configuration and none of this\n" +
			"process's credentials, tunnelling a public URL to --origin. It records the\n" +
			"session in --session-directory, publishes the URL once cloudflared prints one,\n" +
			"and stops a tunnel that has not opened within " + OpenBound.String() + ". It runs until tunnel\n" +
			"stop or an interrupt, and records how the session ended in result.json for stop\n" +
			"to verify.",
		Example: "  infraweave-lab tunnel run --binary \"$RUNNER_TEMP/cloudflared\" --origin http://127.0.0.1:8099 --session-directory \"$RUNNER_TEMP/tunnel\" &",
		Args:    cobra.NoArgs,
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
	run.Flags().String("binary", "", "cloudflared executable to run.\n"+
		"Values: the file tunnel install wrote.\n"+
		"Default: none; it is required.\n"+
		"When: always.")
	run.Flags().String("origin", "", "Local origin the tunnel forwards to: the hosted-vcs-providers webhook ingress.\n"+
		"Values: http://127.0.0.1:<port> or http://localhost:<port>, with no path; any\n"+
		"other origin is refused.\n"+
		"Default: none; it is required.\n"+
		"When: always.")
	url := &cobra.Command{
		Use:   "url",
		Short: "Wait for the session's tunnel to open and print its URL",
		Long: "url waits up to --wait for the session's tunnel to open and prints its URL; a\n" +
			"--wait of 0 checks once. It fails, naming the bound, when the tunnel does not\n" +
			"open within " + OpenBound.String() + " or within the wait. It reads the session directory\n" +
			"alone and writes nothing.",
		Example: "  public=$(infraweave-lab tunnel url --session-directory \"$RUNNER_TEMP/tunnel\" --wait 2m)",
		Args:    cobra.NoArgs,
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
		Long: "stop writes stop.json to ask the session's tunnel run to stop, waits up to 15s\n" +
			"for it to record how the session ended, and fails when a tunnel that opened\n" +
			"exited on its own rather than on request.",
		Example: "  infraweave-lab tunnel stop --session-directory \"$RUNNER_TEMP/tunnel\"",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := session(cmd, load)
			if err != nil {
				return err
			}
			return Stop(cmd.Context(), s)
		},
	}
	url.Flags().Duration("wait", DefaultWait, "How long url waits for the tunnel to open.\n"+
		"Values: a duration, such as 30s or 2m; 0 checks once.\n"+
		"When: to wait longer on a slow runner, or 0 to poll from a script.")
	for _, c := range []*cobra.Command{run, url, stop} {
		c.Flags().String("session-directory", "", "Private directory of one tunnel session: run writes session.json, ready.json\n"+
			"and result.json there, stop writes stop.json, and url reads ready.json.\n"+
			"Values: a directory readable by its owner alone; run needs one that holds no\n"+
			"earlier session.\n"+
			"Default: none; it is required.\n"+
			"When: always; pass the same directory to run, url and stop.")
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
