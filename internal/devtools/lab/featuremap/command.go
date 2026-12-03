package featuremap

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// Settings are the maps commands' settings, the maps section of
// infraweave-lab's configuration.
type Settings struct {
	// Output is the file the joined map is written to.
	Output string `mapstructure:"output"`
	// Commit is the commit the recorded run tested, which the read map
	// names.
	Commit string `mapstructure:"commit"`
	// Directory and MaxAge are maps check's settings.
	Directory string        `mapstructure:"directory"`
	MaxAge    time.Duration `mapstructure:"max-age"`
}

// Tested returns the directories, relative to the repository, of the
// packages whose tests the recorded runs ran.
type Tested func(ctx context.Context) ([]string, error)

// ErrNoOutput is returned when a maps subcommand names no file to write.
var ErrNoOutput = errors.New("maps: --output names no file")

// NewCommand returns the maps command and its features subcommand; load
// reads their settings.
// maps reads gives each package tested lists an entry, an empty one when
// its tests read nothing outside it, so maps check can tell a package the
// map never saw from one that reads nothing; a nil tested adds none.
func NewCommand(load func(*cobra.Command) (Settings, error), tested Tested) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "maps",
		Short: "Build the selection maps the plan reads",
		Long: "maps builds the selection maps infraweave-lab plan reads to choose what a change\n" +
			"runs. Each subcommand joins what recorded runs wrote into the one map a commit's\n" +
			"selection-maps artifact carries; plan uses the maps at a pull request's\n" +
			"merge-base, or the newest older ones, and runs everything when none exist.",
		Example: "  # Join the feature maps every partition's recorded run wrote\n" +
			"  infraweave-lab maps features -o features.json out/lab/*/features.json\n\n" +
			"  # Merge the reads the unit and native runs recorded\n" +
			"  infraweave-lab maps reads -o reads.json --commit \"$GITHUB_SHA\" reads/",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	features := &cobra.Command{
		Use:   "features -o " + selection.FeaturesFile + " <fragment>...",
		Short: "Join the partitions' recorded feature maps into one",
		Long: "features joins the " + selection.FeaturesFile + " that each partition's run --record-features\n" +
			"wrote: every feature covers the union of the packages and steps the maps record\n" +
			"for it. Maps of different commits, and a feature that covers no package, are\n" +
			"refused.",
		Example: "  # Join the core and runs partitions' maps into one\n" +
			"  infraweave-lab maps features -o features.json out/lab/core/features.json out/lab/runs/features.json",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.Output == "" {
				return ErrNoOutput
			}
			parts := make([]*selection.Features, 0, len(args))
			for _, file := range args {
				m, err := Read(file)
				if err != nil {
					return err
				}
				parts = append(parts, m)
			}
			joined, err := Join(parts...)
			if err != nil {
				return err
			}
			if err := Write(s.Output, joined); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "joined %d maps: %d features at %s in %s\n",
				len(parts), len(joined.Features), joined.Commit, s.Output)
			return err //nolint:wrapcheck // a write to the caller's writer
		},
	}
	features.Flags().StringP("output", "o", "", "File to write the joined "+selection.FeaturesFile+" to.\n"+
		"Values: a path; its directory must exist, and an existing file is replaced.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always, naming the file the selection-maps artifact uploads.")
	cmd.AddCommand(features, newReads(load, tested))
	return cmd
}

// ErrNoCommit is returned when maps reads names no commit.
var ErrNoCommit = errors.New("maps reads: --commit names no commit")

func newReads(load func(*cobra.Command) (Settings, error), tested Tested) *cobra.Command {
	reads := &cobra.Command{
		Use:   "reads -o " + selection.ReadsFile + " --commit <commit> <recording directory>",
		Short: "Merge the repository reads recorded runs wrote into the read map",
		Long: "reads merges the JSON lines each test binary appends to the directory\n" +
			"INFRAWEAVE_TEST_READS names, one file per binary, into the read map " + selection.ReadsFile + ":\n" +
			"each package directory with the files its tests read outside it and the\n" +
			"directories they walked, and each tested package with no such read an empty\n" +
			"entry. Recordings of several runs, such as the unit runs on\n" +
			"three systems and the native run, may share the directory, since each binary's\n" +
			"file has a name of its own. A line that does not decode, or names a path that\n" +
			"is not clean and relative, is refused.",
		Example: "  # The merge queue's maps job, with every run's recordings downloaded into reads/\n" +
			"  infraweave-lab maps reads -o reads.json --commit \"$GITHUB_SHA\" reads/",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.Output == "" {
				return ErrNoOutput
			}
			if s.Commit == "" {
				return ErrNoCommit
			}
			m, err := repofiles.Merge(args[0], s.Commit)
			if err != nil {
				return err //nolint:wrapcheck // repofiles names the recording
			}
			if tested != nil {
				dirs, err := tested(cmd.Context())
				if err != nil {
					return fmt.Errorf("%w: %w", ErrRecord, err)
				}
				for _, d := range dirs {
					if _, ok := m.Reads[d]; !ok {
						m.Reads[d] = repofiles.Paths{Files: []string{}, Dirs: []string{}}
					}
				}
			}
			raw, err := evidence.MarshalJSON(m)
			if err != nil {
				return fmt.Errorf("%w: %w", ErrRecord, err)
			}
			if err := evidence.WritePrivate(s.Output, raw); err != nil {
				return fmt.Errorf("%w: %w", ErrRecord, err)
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "merged the reads of %d packages at %s in %s\n", len(m.Reads), m.Commit, s.Output)
			return err //nolint:wrapcheck // a write to the caller's writer
		},
	}
	reads.Flags().StringP("output", "o", "", "File to write the read map "+selection.ReadsFile+" to.\n"+
		"Values: a path; its directory must exist, and an existing file is replaced.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always, naming the file the selection-maps artifact uploads.")
	reads.Flags().String("commit", "", "Commit the recorded runs tested, which the map records.\n"+
		"Values: a full 40-hex commit hash; anything else is refused.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always; in CI, the commit the merge queue tested, $GITHUB_SHA.")
	return reads
}
