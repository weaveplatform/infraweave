package lab

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
)

// newSeedRepository returns seed-repository, which pushes the fixed history
// to one empty repository. It takes no settings: the hosted-vcs-providers
// roots run it from a Terraform provisioner, whose environment carries
// SEED_USER and SEED_TOKEN.
func newSeedRepository(t tools) *cobra.Command {
	return &cobra.Command{
		Use:   "seed-repository URL",
		Short: "Push the fixed history to one empty hosted repository",
		Long: "seed-repository pushes the fixed history every hosted-vcs-providers repository\n" +
			"starts with to the empty repository at URL: commits base, tagged (with the\n" +
			"annotated tag v1), head on main, and dev on head. Every date and the identity\n" +
			"are fixed and no git configuration is read, so each push writes the commits\n" +
			"internal/vcs/adapters/labrepo names. main is pushed first and alone, then dev and v1.\n\n" +
			"It is what the hosted-vcs-providers roots run for each repository they create.\n" +
			"With SEED_TOKEN set, git authenticates as SEED_USER (git when unset) with that\n" +
			"token through a credential helper that reads both from the environment;\n" +
			"otherwise git's own credentials apply. git's standard error is passed through.",
		Example: "  SEED_USER=seeder SEED_TOKEN=... infraweave-lab seed-repository https://git.example/acme/infra.git",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			environ := t.environ()
			getenv := func(name string) string {
				var value string
				for _, kv := range environ {
					if k, v, ok := strings.Cut(kv, "="); ok && k == name {
						value = v
					}
				}
				return value
			}
			return hostedvcsproviders.Seed(cmd.Context(), t.commands, t.git, environ, cmd.ErrOrStderr(), //nolint:wrapcheck // Seed names the git command that failed
				hostedvcsproviders.SeedSettings{URL: args[0], User: getenv("SEED_USER"), Token: getenv("SEED_TOKEN")})
		},
	}
}
