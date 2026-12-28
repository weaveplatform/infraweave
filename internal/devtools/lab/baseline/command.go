package baseline

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
)

// Settings are the baseline commands' settings, the baseline section of
// infraweave-lab's configuration.
type Settings struct {
	// Output is the directory a baseline is written to.
	Output string `mapstructure:"output"`
	// Commit is the commit the run tested, or for baseline publish the
	// main commit it publishes for.
	Commit string `mapstructure:"commit"`
	// Base is the directory of main's baseline the run's test selection named.
	Base string `mapstructure:"base"`
	// Cover is the directory baseline merge lays the merged coverage out
	// in for make cover.
	Cover string `mapstructure:"cover"`
	// MainOnly makes baseline fetch take the main-only entries alone, of the
	// newest record at or before the commit.
	MainOnly bool `mapstructure:"main-only"`
}

// Repository is what the baseline commands read from the repository and
// GitHub.
type Repository struct {
	// Root returns the repository holding the working directory, where go
	// and gh run.
	Root func(ctx context.Context) (string, error)
	// Tree returns the capability profiles and parallel job partitions of
	// the repository at root.
	Tree func(root string) (Tree, error)
	// GH returns gh run in root.
	GH func(root string) selection.GH
	// Changed returns the paths, relative to root, that differ between
	// commit and the commit checked out at root.
	Changed func(ctx context.Context, root, commit string) ([]string, error)
	// Ancestry returns the commit checked out at root and all its
	// ancestors, each commit before its parents.
	Ancestry func(ctx context.Context, root string) ([]string, error)
	// FirstParents returns commit and the first parents a record is looked
	// up among, newest first.
	FirstParents func(ctx context.Context, root, commit string) ([]string, error)
	// Module is the module path the coverage profiles name files by.
	Module string
	// Go and Commands run go tool covdata.
	Go       string
	Commands command.Runner
}

// open returns the repository's root and what Contribute reads of its
// checkout.
func (r Repository) open(ctx context.Context) (string, Main, error) {
	root, err := r.Root(ctx)
	if err != nil {
		return "", Main{}, err
	}
	tree, err := r.Tree(root)
	if err != nil {
		return "", Main{}, err
	}
	m := Main{
		Tree: tree, GH: r.GH(root),
		Layout: Layout{
			Go: r.Go, Commands: r.Commands, Dir: root, Module: r.Module,
			Changed: func(ctx context.Context, commit string) ([]string, error) { return r.Changed(ctx, root, commit) },
		},
		Ancestry: func(ctx context.Context) ([]string, error) { return r.Ancestry(ctx, root) },
	}
	return root, m, nil
}

// ErrSettings is returned when a baseline subcommand lacks a setting it
// needs.
var ErrSettings = errors.New("baseline")

// NewCommand returns the baseline command with its merge, check, fetch
// and publish subcommands; load reads their settings and repo the repository
// and GitHub they read.
func NewCommand(load func(*cobra.Command) (Settings, error), repo Repository) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "baseline",
		Short: "Merge, check, fetch and publish main's coverage baseline",
		Long: "baseline keeps main's coverage baseline: one entry per unit system, for the Go\n" +
			"acceptance packages, per capability profile and per parallel job partition. A\n" +
			"pull request's coverage job fetches the baseline its test selection named, merges the run's\n" +
			"coverage into it, replacing the entries the run produced and dropping those of\n" +
			"deleted capability profiles and parallel job partitions, enforces the\n" +
			"gate over the result with make cover and uploads it as the run's baseline; the\n" +
			"push to main publishes the landed run's as main's.",
		Example: "  # The coverage job: main's baseline, merged with the run's coverage\n" +
			"  infraweave-lab baseline fetch -o base \"$MAPS_COMMIT\"\n" +
			"  infraweave-lab baseline merge -o baseline --commit \"$GITHUB_SHA\" --base base --cover cover run/\n" +
			"  make cover",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newMerge(load, repo), newCheck(load), newFetch(load, repo), newPublish(load, repo))
	return cmd
}

func outputFlag(cmd *cobra.Command) {
	cmd.Flags().StringP("output", "o", "", "Directory to write the baseline to.\n"+
		"Values: a path that does not exist or is an empty directory.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always, naming the directory the coverage-baseline artifact uploads.")
}

func commitFlag(cmd *cobra.Command, what string) {
	cmd.Flags().String("commit", "", what+".\n"+
		"Values: a full 40-character commit hash.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always; CI passes $GITHUB_SHA.")
}

func newMerge(load func(*cobra.Command) (Settings, error), repo Repository) *cobra.Command {
	merge := &cobra.Command{
		Use:   "merge -o <directory> --commit <commit> [--base <directory>] [--cover <directory>] <run directory>",
		Short: "Merge a run's coverage with main's baseline into the run's baseline",
		Long: "merge reads the coverage artifacts a run uploaded, downloaded into the run\n" +
			"directory each in a directory of its name, which it matches exactly against the\n" +
			"working tree's capability profiles: cover-unit-<system>/coverage.out is entry\n" +
			"unit/<system>, cover-local-machine-go-acceptance-packages/coverage.out entry\n" +
			"go-acceptance-packages, every GOCOVERDIR of\n" +
			"cover-local-machine-product-feature-acceptance-<name> entry\n" +
			"capability-profile/local-machine/product-feature-acceptance/<name>, and the\n" +
			"GOCOVERDIRs of cover-<hosting-environment>-<capability-profile> entry\n" +
			"capability-profile/<hosting-environment>/<capability-profile>. Each entry the run\n" +
			"produced replaces main's; main's other entries stay while the working tree still\n" +
			"has their capability profile or parallel job partition. Covdata\n" +
			"entries keep one counter file per binary, and one copy of each meta file serves\n" +
			"them all. --cover writes the result as one text profile for make\n" +
			"cover, without each entry's blocks of the files changed since its commit, which\n" +
			"no longer describe the checked-out tree. It prints what came from where as\n" +
			"Markdown, for the job summary.",
		Example: "  infraweave-lab baseline merge -o baseline --commit \"$GITHUB_SHA\" --base base --cover cover run/",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.Output == "" {
				return fmt.Errorf("%w: --output names no directory", ErrSettings)
			}
			_, main, err := repo.open(cmd.Context())
			if err != nil {
				return err
			}
			r, err := Merge(cmd.Context(), Options{
				Layout: main.Layout, Base: s.Base, Run: args[0], Commit: s.Commit, Output: s.Output, Tree: main.Tree,
			})
			if err != nil {
				return err
			}
			if s.Cover != "" {
				if err := Expand(cmd.Context(), s.Output, s.Cover, main.Layout); err != nil {
					return err
				}
			}
			return r.write(cmd.OutOrStdout(), s.Base != "")
		},
	}
	outputFlag(merge)
	commitFlag(merge, "Commit the run tested, which the baseline names")
	merge.Flags().String("base", "", "Directory of main's baseline that the run's test selection named, whose entries fill in\n"+
		"what the run did not produce.\n"+
		"Values: a directory holding "+File+", as baseline fetch writes it.\n"+
		"Default: none; the baseline holds what the run produced alone.\n"+
		"When: in the coverage job; a run on main of a capability profile no pull request runs\n"+
		"uploads its coverage alone.")
	merge.Flags().String("cover", "", "Directory to write the merged coverage to for make cover, as the one text\n"+
		"profile "+ExpandedProfile+", which holds the blocks of the checked-out tree:\n"+
		"each entry's blocks of a file changed since its commit are left out.\n"+
		"Values: a path that does not exist or is an empty directory.\n"+
		"Default: none; no profile is written.\n"+
		"When: in the coverage job, with cover, before make cover; it needs the history\n"+
		"back to the oldest entry's commit.")
	return merge
}

// write prints the report as Markdown.
func (r *Report) write(w io.Writer, base bool) error {
	var b strings.Builder
	b.WriteString("### Coverage baseline\n\n")
	fmt.Fprintf(&b, "%d entries from this run", len(r.Ran))
	if base {
		fmt.Fprintf(&b, ", %d kept from main's baseline, %d dropped with their capability profile or parallel job partition, %d parts superseded",
			len(r.Kept), len(r.Dropped), len(r.Superseded))
	}
	b.WriteString(".\n")
	for _, name := range r.Dropped {
		fmt.Fprintf(&b, "\n- dropped `%s`", name)
	}
	if len(r.Dropped) > 0 {
		b.WriteString("\n")
	}
	_, err := io.WriteString(w, b.String())
	return err //nolint:wrapcheck // a write to standard output
}

func newCheck(load func(*cobra.Command) (Settings, error)) *cobra.Command {
	check := &cobra.Command{
		Use:   "check --commit <commit> <directory>",
		Short: "Read back a baseline as a coverage gate reads it",
		Long: "check reads back the baseline in the directory as a pull request's coverage gate\n" +
			"reads it: " + File + " loads and names --commit, each profile entry holds its\n" +
			"profile and each covdata entry's counters have their meta files. A job runs it\n" +
			"before it uploads the coverage-baseline-<commit> artifact, so a baseline that\n" +
			"does not load fails the job instead of being published.",
		Example: "  infraweave-lab baseline check --commit \"$GITHUB_SHA\" baseline/",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.Commit == "" {
				return fmt.Errorf("%w: --commit names no commit", ErrSettings)
			}
			return Check(args[0], s.Commit)
		},
	}
	commitFlag(check, "Commit the baseline must name")
	return check
}

func newFetch(load func(*cobra.Command) (Settings, error), repo Repository) *cobra.Command {
	fetch := &cobra.Command{
		Use:   "fetch -o <directory> [--main-only] <commit>",
		Short: "Download the coverage baseline main published for a commit",
		Long: "fetch downloads, with gh, the coverage baseline of the record of the commit into\n" +
			"the output directory and checks that it is that commit's. The record is the\n" +
			selection.BaselinePrefix + "<commit> artifact main published, or, before the publish\n" +
			"workflow finishes, the one the landed pull request's run uploaded for its merge\n" +
			"commit of the same tree, rekeyed to the commit as baseline publish does. The test selection\n" +
			"names the commit: the one whose maps it read. It takes an ancestor's baseline only\n" +
			"where the landed record does, when that run recorded no coverage and the commit\n" +
			"holds its first parent's.\n\n" +
			"It joins the coverage of the capability profiles no pull request runs, which their\n" +
			"workflows' newest " + fmt.Sprint(selection.ContributionRuns) + " runs on main uploaded for a commit HEAD descends from, so a run\n" +
			"that ended after the baseline was published counts too. Of two runs of a capability\n" +
			"profile, the one of the newer commit is its entry. It needs the whole history, and\n" +
			"prints each main-only entry with the commit it was recorded at as Markdown.",
		Example: "  infraweave-lab baseline fetch -o base \"$(jq -r .maps test-selection.json)\"\n\n" +
			"  # What main holds of the cloud's coverage now\n" +
			"  infraweave-lab baseline fetch -o base \"$(git rev-parse origin/main)\"",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.Output == "" {
				return fmt.Errorf("%w: --output names no directory", ErrSettings)
			}
			ctx := cmd.Context()
			root, main, err := repo.open(ctx)
			if err != nil {
				return err
			}
			return contributed(cmd, s.Output, main, func(dir string) error {
				if !s.MainOnly {
					return Fetch(ctx, main.GH, main.Tree, args[0], dir)
				}
				chain, err := repo.FirstParents(ctx, root, args[0])
				if err != nil {
					return err
				}
				from, err := FetchMainOnly(ctx, main.GH, chain, main.Tree, dir)
				if err == nil && from == "" {
					_, err = fmt.Fprintf(cmd.OutOrStdout(), "No baseline of this schema is recorded for %s or its %d newest first parents.\n\n", args[0], len(chain)-1)
				}
				return err //nolint:wrapcheck // this package's error or a write to standard output
			})
		},
	}
	outputFlag(fetch)
	fetch.Flags().Bool("main-only", false, "Take only the entries of the capability profiles no pull request runs, from the\n"+
		"newest record of the commit or of its first parents, and none without a record.\n"+
		"Values: true or false.\n"+
		"Default: false: the whole baseline of the commit's own record, or a failure without one.\n"+
		"When: in the coverage job of a run that read no maps and so selected everything: it\n"+
		"produces every other entry itself.")
	return fetch
}

func newPublish(load func(*cobra.Command) (Settings, error), repo Repository) *cobra.Command {
	publish := &cobra.Command{
		Use:   "publish -o <directory> --commit <commit> <directory>",
		Short: "Rekey a landed run's coverage baseline to the main commit it lands as",
		Long: "publish copies the baseline a pull request's run left to the output directory as\n" +
			"the baseline of --commit, the main commit the pull request landed as with the same\n" +
			"tree: the baseline and every entry the run produced name it, and the entries kept\n" +
			"from older runs keep their commits. It joins the coverage of the capability\n" +
			"profiles no pull request runs as baseline fetch does, so a run on main that ended\n" +
			"since the pull request's is in the baseline main publishes, and prints the same\n" +
			"list.",
		Example: "  infraweave-lab baseline publish -o published --commit \"$GITHUB_SHA\" landed/",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.Output == "" {
				return fmt.Errorf("%w: --output names no directory", ErrSettings)
			}
			_, main, err := repo.open(cmd.Context())
			if err != nil {
				return err
			}
			return contributed(cmd, s.Output, main, func(dir string) error {
				return Publish(args[0], dir, s.Commit, main.Tree)
			})
		},
	}
	outputFlag(publish)
	commitFlag(publish, "Main commit the landed pull request became")
	return publish
}

// contributed writes the baseline write leaves in a scratch directory to
// out with main's contributions, and prints its main-only entries as
// Markdown.
func contributed(cmd *cobra.Command, out string, main Main, write func(dir string) error) error {
	dir, err := os.MkdirTemp("", "baseline-")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrBaseline, err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if err := write(dir); err != nil {
		return err
	}
	r, err := Contribute(cmd.Context(), dir, out, main)
	if err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString("### Main-only coverage\n\n")
	if len(r.MainOnly) == 0 {
		b.WriteString("None is recorded.\n")
	}
	for _, name := range slices.Sorted(maps.Keys(r.MainOnly)) {
		fmt.Fprintf(&b, "- `%s`, recorded at %s\n", name, r.MainOnly[name])
	}
	for _, what := range r.Skipped {
		fmt.Fprintf(&b, "- skipped %s: it is of another schema\n", what)
	}
	_, err = io.WriteString(cmd.OutOrStdout(), b.String())
	return err //nolint:wrapcheck // a write to standard output
}
