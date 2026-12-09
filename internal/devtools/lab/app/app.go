package app

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/vcs/labrepo"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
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
func NewCommand(load func(*cobra.Command) (Settings, error), getenv func(string) string, hooks githubapp.Hooks) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "app",
		Short: "Set up, check and restore the GitHub lab's dedicated App",
		Long: "app manages the GitHub App the VCS lab's github provider delivers webhooks\n" +
			"through. Between runs its hook is parked at a fixed URL; a run leases it to its\n" +
			"own tunnel after journaling how to restore it. secret is the operator's one-time\n" +
			"setup, check proves a run's environment holds a ready App before anything is\n" +
			"provisioned, and restore puts the hook back after a failed run.\n\n" +
			"The App's credentials come from the environment alone, never from a flag or a\n" +
			"file, and every error is scrubbed of them.",
		Example: "  infraweave-lab app check\n" +
			"  infraweave-lab app restore --journal-directory test/acceptance/out/lab/vcs/hooks",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	secret := &cobra.Command{
		Use:   "secret",
		Short: "Write the App's derived webhook secret to a new private file; make no API call",
		Long: "secret derives the dedicated App's webhook secret from the App ID in " + labrepo.EnvUser + "\n" +
			"and its private key in " + labrepo.EnvToken + ", writes it to the new private --secret-file,\n" +
			"and prints the key's fingerprint and the setup readiness to record as\n" +
			githubapp.EnvReady + ". It makes no API call.",
		Example: "  " + labrepo.EnvUser + "=<app id> " + labrepo.EnvToken + "=\"$(cat app.pem)\" \\\n" +
			"    infraweave-lab app secret --secret-file ./webhook-secret",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.SecretFile == "" {
				return fmt.Errorf("%w: --secret-file is required", githubapp.ErrHook)
			}
			return scrub(getenv, githubapp.WriteAppSetup(s.SecretFile, getenv(labrepo.EnvUser), []byte(getenv(labrepo.EnvToken)), cmd.OutOrStdout()))
		},
	}
	secret.Flags().String("secret-file", "", "New private file to write the derived webhook secret to.\n"+
		"Values: a path that does not exist yet; an existing file is refused.\n"+
		"Default: none; it is required.\n"+
		"When: once, when an operator sets up the App's webhook secret.")
	check := &cobra.Command{
		Use:   "check",
		Short: "Check the App's recorded setup readiness without an API call",
		Long: "check fails, naming the variable at fault, unless " + githubapp.EnvAppID + " and " + githubapp.EnvAppKey + "\n" +
			"hold a valid App key, " + githubapp.EnvReady + " is that key's setup readiness, and\n" +
			githubapp.EnvParkedURL + " is a valid parked hook URL. It makes no API call and writes nothing;\n" +
			"run it before a GitHub lab run provisions anything.",
		Example: "  infraweave-lab app check",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if _, err := load(cmd); err != nil {
				return err
			}
			return scrub(getenv, githubapp.Check(getenv))
		},
	}
	restore := &cobra.Command{
		Use:   "restore",
		Short: "Restore the App hook of every cleanup journal a failed run left",
		Long: "restore reads every hook cleanup journal in --journal-directory and, through the\n" +
			"GitHub API with the App's JWT, points the App's hook back where the journal says\n" +
			"it was, verifying every property it changed. It reads the App ID and key from\n" +
			labrepo.EnvUser + " and " + labrepo.EnvToken + ", and fails naming every hook it cannot\n" +
			"restore. A directory without journals restores nothing and needs no credential.",
		Example: "  infraweave-lab app restore --journal-directory test/acceptance/out/lab/vcs/hooks",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.JournalDirectory == "" {
				return fmt.Errorf("%w: --journal-directory is required", githubapp.ErrHook)
			}
			return scrub(getenv, githubapp.RestoreAll(cmd.Context(), s.JournalDirectory, hooks, getenv(labrepo.EnvUser), []byte(getenv(labrepo.EnvToken))))
		},
	}
	restore.Flags().String("journal-directory", "", "Private directory of the hook cleanup journals a hosted-vcs-providers run writes.\n"+
		"Values: the run's hook journal directory, which the manifest's vcs.hookJournals\n"+
		"names.\n"+
		"Default: none; it is required.\n"+
		"When: after a github run on hosted-vcs-providers that failed, so the hook returns\n"+
		"to its parked URL.")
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
	for _, pair := range [][2]string{{labrepo.EnvUser, labrepo.EnvToken}, {githubapp.EnvAppID, githubapp.EnvAppKey}} {
		key := getenv(pair[1])
		r.Secret(key, "[redacted "+pair[1]+"]")
		if derived, derr := githubapp.DeriveAppKey(getenv(pair[0]), []byte(key)); derr == nil {
			r.Secret(derived.Secret(), "[redacted webhook secret]")
		}
	}
	return r.ScrubError(err) //nolint:wrapcheck // the message is err's, scrubbed
}
