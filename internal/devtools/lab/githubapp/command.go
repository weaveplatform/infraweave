package githubapp

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/vcs/labrepo"
)

// Settings are the app commands' settings, the app section of
// infraweave-lab's configuration.
type Settings struct {
	// SecretFile is the new private file app secret writes the derived
	// webhook secret to.
	SecretFile string `mapstructure:"secret-file"`
	// JournalDirectory holds the cleanup journals app restore resumes.
	JournalDirectory string `mapstructure:"journal-directory"`
}

// NewCommand returns the app command and its secret, check and restore
// subcommands; load reads their settings, getenv the App's credentials and
// hooks builds the client restore calls GitHub through. The credentials
// come from the environment alone, never from a flag or a file.
func NewCommand(load func(*cobra.Command) (Settings, error), getenv func(string) string, hooks Hooks) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "app",
		Short: "Set up, check and restore the GitHub lab's dedicated App",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	secret := &cobra.Command{
		Use:   "secret",
		Short: "Write the App's derived webhook secret to a new private file; make no API call",
		Long: "secret derives the dedicated App's webhook secret from the App ID in " + labrepo.EnvUser + "\n" +
			"and its private key in " + labrepo.EnvToken + ", writes it to the new private --secret-file,\n" +
			"and prints the key's fingerprint and the setup readiness to record.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.SecretFile == "" {
				return fmt.Errorf("%w: --secret-file is required", ErrHook)
			}
			return scrub(getenv, WriteAppSetup(s.SecretFile, getenv(labrepo.EnvUser), []byte(getenv(labrepo.EnvToken)), cmd.OutOrStdout()))
		},
	}
	secret.Flags().String("secret-file", "", "new private file for the one-time operator setup")
	check := &cobra.Command{
		Use:   "check",
		Short: "Check the App's recorded setup readiness without an API call",
		Long: "check fails, naming the variable at fault, unless " + EnvAppID + " and " + EnvAppKey + "\n" +
			"hold a valid App key, " + EnvReady + " is that key's setup readiness, and\n" +
			EnvParkedURL + " is a valid parked hook URL.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := load(cmd); err != nil {
				return err
			}
			return scrub(getenv, Check(getenv))
		},
	}
	restore := &cobra.Command{
		Use:   "restore",
		Short: "Restore the App hook of every cleanup journal a failed run left",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.JournalDirectory == "" {
				return fmt.Errorf("%w: --journal-directory is required", ErrHook)
			}
			return scrub(getenv, RestoreAll(cmd.Context(), s.JournalDirectory, hooks, getenv(labrepo.EnvUser), []byte(getenv(labrepo.EnvToken))))
		},
	}
	restore.Flags().String("journal-directory", "", "private directory of the lab's hook cleanup journals")
	cmd.AddCommand(secret, check, restore)
	return cmd
}

// scrub removes from err's message every App credential the environment
// holds, and the webhook secret each key derives.
func scrub(getenv func(string) string, err error) error {
	if err == nil {
		return nil
	}
	r := &evidence.Redactor{}
	for _, pair := range [][2]string{{labrepo.EnvUser, labrepo.EnvToken}, {EnvAppID, EnvAppKey}} {
		key := getenv(pair[1])
		r.Secret(key, "[redacted "+pair[1]+"]")
		if derived, derr := DeriveAppKey(getenv(pair[0]), []byte(key)); derr == nil {
			r.Secret(derived.Secret(), "[redacted webhook secret]")
		}
	}
	return r.ScrubError(err) //nolint:wrapcheck // the message is err's, scrubbed
}
