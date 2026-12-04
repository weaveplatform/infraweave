// Command infraweave-lab manages only the scheduled verification lab's resources.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/password"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
)

func main() {
	os.Exit(run())
}

func run() int {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := command().ExecuteContext(ctx); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

func command() *cobra.Command {
	return newCommand(os.Getenv, githubapp.NewAppHooks, tunnel.Pinned)
}

func newCommand(getenv func(string) string, hooks githubapp.Hooks, tool tunnel.Tool) *cobra.Command {
	root := &cobra.Command{Use: "infraweave-lab", Short: "Manage verification-only acceptance lab resources", SilenceUsage: true, SilenceErrors: true}
	var secretFile string
	setup := &cobra.Command{
		Use:   "app-setup",
		Short: "Write the derived App hook secret to a new private file; make no API calls",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if secretFile == "" {
				return fmt.Errorf("%w: --secret-file is required", githubapp.ErrHook)
			}
			return githubapp.WriteAppSetup(secretFile, getenv("INFRAWEAVE_TEST_VCS_USER"), []byte(getenv("INFRAWEAVE_TEST_VCS_TOKEN")), cmd.OutOrStdout())
		},
	}
	setup.Flags().StringVar(&secretFile, "secret-file", "", "New0600 file for the one-time operator setup")
	readiness := &cobra.Command{
		Use:   "app-readiness",
		Short: "Validate the operator setup attestation without an API call",
		Args:  cobra.NoArgs,
		RunE:  func(_ *cobra.Command, _ []string) error { return githubapp.Check(getenv) },
	}
	var directory string
	restore := &cobra.Command{
		Use:   "restore-app",
		Short: "Restore owned App hook journals after a failed lab",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if directory == "" {
				return fmt.Errorf("%w: --journal-directory is required", githubapp.ErrHook)
			}
			return githubapp.RestoreAll(cmd.Context(), directory, hooks, getenv("INFRAWEAVE_TEST_VCS_USER"), []byte(getenv("INFRAWEAVE_TEST_VCS_TOKEN")))
		},
	}
	restore.Flags().StringVar(&directory, "journal-directory", "", "Private lab hook cleanup directory")
	var destination string
	install := &cobra.Command{
		Use:   "install-tunnel",
		Short: "Install the checksum-pinned Linux quick-tunnel binary",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return tunnel.Install(cmd.Context(), tool, runtime.GOOS, runtime.GOARCH, destination)
		},
	}
	install.Flags().StringVar(&destination, "destination", "", "New file for the verified executable")
	var binary, origin, session string
	run := &cobra.Command{Use: "tunnel", Short: "Run one ephemeral account-free tunnel until signaled", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		if binary == "" || origin == "" || session == "" {
			return tunnel.ErrTunnel
		}
		process, err := tunnel.Process(cmd.Context(), binary, origin, session)
		if err != nil {
			return err
		}
		return tunnel.Run(cmd.Context(), process, session)
	}}
	run.Flags().StringVar(&binary, "binary", "", "Checksum-verified cloudflared executable")
	run.Flags().StringVar(&origin, "origin", "", "Local webhook ingress origin")
	run.Flags().StringVar(&session, "session-directory", "", "Fresh private directory for this tunnel session")
	urlCommand := &cobra.Command{Use: "tunnel-url", Short: "Read the established current-session URL", Args: cobra.NoArgs, RunE: func(cmd *cobra.Command, _ []string) error {
		value, err := tunnel.ReadURL(session)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(cmd.OutOrStdout(), value)
		return err
	}}
	urlCommand.Flags().StringVar(&session, "session-directory", "", "Current private tunnel session")
	stopCommand := &cobra.Command{
		Use:   "stop-tunnel",
		Short: "Request an owned stop and verify the joined terminal outcome",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return tunnel.Stop(cmd.Context(), session) },
	}
	stopCommand.Flags().StringVar(&session, "session-directory", "", "Current private tunnel session")
	var pkiDirectory string
	pkiCommand := &cobra.Command{Use: "pki", Short: "Create an isolated FIPS-compatible lab TLS fixture", Args: cobra.NoArgs, RunE: func(_ *cobra.Command, _ []string) error {
		return pki.Issue(pkiDirectory)
	}}
	pkiCommand.Flags().StringVar(&pkiDirectory, "directory", "", "New private batch PKI directory")
	var manifest string
	verify := &cobra.Command{
		Use:   "verify-lab",
		Short: "Verify owned Terraform services and actual Kubernetes readiness without provisioning",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if manifest == "" {
				return fmt.Errorf("%w: --manifest is required", deployment.ErrLab)
			}
			d, err := deployment.ReadDeployment(manifest)
			if err != nil {
				return err
			}
			return deployment.VerifyDeployment(cmd.Context(), d, deployment.Docker)
		},
	}
	verify.Flags().StringVar(&manifest, "manifest", "", "Private Terraform acceptance manifest")
	root.AddCommand(setup, readiness, restore, install, run, urlCommand, stopCommand, pkiCommand, verify, hashPasswordCommand())
	return root
}

// errScheme reports a --scheme hash-password does not know.
var errScheme = errors.New("hash-password: --scheme must be break-glass or dex")

// hashPasswordCommand prints the hash of the password on standard input:
// break-glass is password hash's pbkdf2 and dex its bcrypt.
func hashPasswordCommand() *cobra.Command {
	var scheme string
	cmd := &cobra.Command{
		Use:   "hash-password",
		Short: "Print the break-glass or Dex hash of the password read on standard input",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			schemes := map[string]string{"break-glass": password.PBKDF2, "dex": password.Bcrypt}
			if _, ok := schemes[scheme]; !ok {
				return errScheme
			}
			return password.Hash(schemes[scheme], cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&scheme, "scheme", "", "break-glass, the hash infraweave auth hash-password prints, or dex, bcrypt for a Dex static password")
	return cmd
}
