package app

import (
	"context"
	"fmt"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/vcs/adapters/labrepo"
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
	// Parked parks the App's hook without a journal.
	Parked bool `mapstructure:"parked"`
}

// NewCommand returns the app command and its secret, check and restore
// subcommands; load reads their settings, getenv the App's credentials and
// hooks builds the client restore calls GitHub through. The credentials
// come from the environment alone, never from a flag or a file.
func NewCommand(load func(*cobra.Command) (Settings, error), getenv func(string) string, hooks githubapp.Hooks) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "app",
		Short: "Set up, check and restore the GitHub provider's dedicated App",
		Long: "app manages the GitHub App the hosted-vcs-providers github provider delivers webhooks\n" +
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
			"run it before a GitHub provider run provisions anything.",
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
		Short: "Restore the App hook of every cleanup journal a failed run left, or park it",
		Long: "restore reads every hook cleanup journal in --journal-directory and, through the\n" +
			"GitHub API with the App's JWT, points the App's hook back where the journal says\n" +
			"it was, verifying every property it changed. It reads the App ID and key from\n" +
			labrepo.EnvUser + " and " + labrepo.EnvToken + ", and fails naming every hook it cannot\n" +
			"restore. A directory without journals restores nothing and needs no credential.\n\n" +
			"restore --parked parks the hook when no journal survives, such as after a cloud\n" +
			"run's machine died: it points the hook of the App in " + githubapp.EnvAppID + " and\n" +
			githubapp.EnvAppKey + " at " + githubapp.EnvParkedURL + " and reads it back. Exactly one\n" +
			"of --journal-directory and --parked is given.",
		Example: "  infraweave-lab app restore --journal-directory test/acceptance/out/lab/vcs/hooks\n" +
			"  " + githubapp.EnvAppID + "=<app id> " + githubapp.EnvAppKey + "=\"$(cat app.pem)\" \\\n" +
			"    " + githubapp.EnvParkedURL + "=<parked url> infraweave-lab app restore --parked",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if (s.JournalDirectory == "") == !s.Parked {
				return fmt.Errorf("%w: give exactly one of --journal-directory and --parked", githubapp.ErrHook)
			}
			if s.Parked {
				return scrub(getenv, park(cmd.Context(), getenv, hooks))
			}
			return scrub(getenv, githubapp.RestoreAll(cmd.Context(), s.JournalDirectory, hooks, getenv(labrepo.EnvUser), []byte(getenv(labrepo.EnvToken))))
		},
	}
	restore.Flags().String("journal-directory", "", "Private directory of the hook cleanup journals a hosted-vcs-providers run writes.\n"+
		"Values: the run's hook journal directory, which the manifest's vcs.hookJournals\n"+
		"names.\n"+
		"Default: none; restore needs it or --parked.\n"+
		"When: after a github run on hosted-vcs-providers that failed, so the hook returns\n"+
		"to its parked URL.")
	restore.Flags().Bool("parked", false, "Park the App's hook at its parked URL without a journal, reading it back.\n"+
		"Values: true or false. The App is the one "+githubapp.EnvAppID+", "+githubapp.EnvAppKey+" and\n"+
		githubapp.EnvParkedURL+" describe; for a cloud run, its hosting environment's.\n"+
		"Default: false: restore from --journal-directory.\n"+
		"When: a run's machine died, its journals are gone, and no run of the same hosting\n"+
		"environment is in flight: parking the hook under a live run sends that run's\n"+
		"deliveries to the parked URL. Each hosting environment has its own App, so runs of\n"+
		"the others do not matter.")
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

// park parks the hook of the App getenv names at its parked URL.
func park(ctx context.Context, getenv func(string) string, hooks githubapp.Hooks) error {
	for _, name := range []string{githubapp.EnvAppID, githubapp.EnvAppKey, githubapp.EnvParkedURL} {
		if getenv(name) == "" {
			return fmt.Errorf("%w: %s is not set", githubapp.ErrHook, name)
		}
	}
	parked, err := githubapp.ParkingConfig(getenv(githubapp.EnvParkedURL))
	if err != nil {
		return fmt.Errorf("%s: %w", githubapp.EnvParkedURL, err)
	}
	client, err := hooks(getenv(githubapp.EnvAppID), []byte(getenv(githubapp.EnvAppKey)))
	if err != nil {
		return err //nolint:wrapcheck // the hook client names the failure
	}
	return githubapp.Park(ctx, client, parked) //nolint:wrapcheck // Park names the failure
}
