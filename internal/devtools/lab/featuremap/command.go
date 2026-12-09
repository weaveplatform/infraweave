package featuremap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/misses"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// Settings are the maps commands' settings, the maps section of
// infraweave-lab's configuration.
type Settings struct {
	// Output is the file the joined map is written to, or for maps fetch
	// and maps publish the directory both maps are.
	Output string `mapstructure:"output"`
	// Commit is the commit the recorded run tested, which the map names,
	// or for maps publish the main commit it publishes for.
	Commit string `mapstructure:"commit"`
	// Base is the directory of main's maps the run's plan read, which
	// maps reads and maps features join with the run's recordings.
	Base string `mapstructure:"base"`
	// Misses are the misses files whose confirmed misses maps publish
	// joins into their features' entries.
	Misses []string `mapstructure:"misses"`
	// Directory and MaxAge are maps check's settings.
	Directory string        `mapstructure:"directory"`
	MaxAge    time.Duration `mapstructure:"max-age"`
}

// Repository is what the maps commands read from the repository and
// GitHub; a nil function reads nothing, and keeps every entry it would
// have checked.
type Repository struct {
	// Tested returns the directories, relative to the repository, of the
	// packages whose tests the unit and native runs record.
	Tested func(ctx context.Context) ([]string, error)
	// Features returns the feature files, relative to test/acceptance.
	Features func(ctx context.Context) ([]string, error)
	// Suites returns the names of the suite files.
	Suites func(ctx context.Context) ([]string, error)
	// Fetch returns the maps of the selection-maps artifact of commit, or
	// of the newest of its first parents that has one, as plan finds them.
	Fetch func(ctx context.Context, commit string) (*selection.Maps, error)
}

// ErrNoOutput is returned when a maps subcommand names no file to write.
var ErrNoOutput = errors.New("maps: --output names no file")

// NewCommand returns the maps command with its features, reads, fetch
// and publish subcommands; load reads their settings and repo the
// repository they join for.
func NewCommand(load func(*cobra.Command) (Settings, error), repo Repository) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "maps",
		Short: "Build the selection maps the plan reads",
		Long: "maps builds the selection maps infraweave-lab plan reads to choose what a change\n" +
			"runs. Each pull request's run joins what it recorded with main's maps for what it\n" +
			"skipped into the maps a commit's selection-maps artifact carries, and main\n" +
			"publishes the landed run's; plan uses the maps at a pull request's merge-base, or\n" +
			"the newest older ones, and runs everything when none exist.",
		Example: "  # Join the feature maps every partition's recorded run wrote with main's\n" +
			"  infraweave-lab maps features -o features.json --commit \"$GITHUB_SHA\" --base main-maps out/lab/*/features.json\n\n" +
			"  # Merge the reads the unit and native runs recorded with main's\n" +
			"  infraweave-lab maps reads -o reads.json --commit \"$GITHUB_SHA\" --base main-maps reads/",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newFeatures(load, repo), newReads(load, repo), newFetch(load, repo), newPublish(load))
	return cmd
}

func outputFlag(cmd *cobra.Command, what string) {
	cmd.Flags().StringP("output", "o", "", "File to write "+what+" to.\n"+
		"Values: a path; its directory must exist, and an existing file is replaced.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always, naming the file the selection-maps artifact uploads.")
}

func baseFlag(cmd *cobra.Command, file string) {
	cmd.Flags().String("base", "", "Directory of main's maps that the run's plan read, whose "+file+" fills in\n"+
		"what the run did not record.\n"+
		"Values: a directory holding "+file+", as maps fetch writes it.\n"+
		"Default: none; the map holds what the run recorded alone.\n"+
		"When: in CI, whenever the plan read maps.")
}

// ErrNoCommit is returned when a maps subcommand that needs a commit names
// none.
var ErrNoCommit = errors.New("maps: --commit names no commit")

func newFeatures(load func(*cobra.Command) (Settings, error), repo Repository) *cobra.Command {
	features := &cobra.Command{
		Use:   "features -o " + selection.FeaturesFile + " [--commit <commit>] [--base <directory>] [<fragment>...]",
		Short: "Join the partitions' and suites' recorded feature maps, and main's, into one",
		Long: "features joins the " + selection.FeaturesFile + " that each partition's and deployed suite's\n" +
			"run --record-features wrote: every feature and suite covers the union of the\n" +
			"packages, and every feature of the steps, the maps record for it. Maps of\n" +
			"different commits, and a feature or suite that covers no package, are refused.\n" +
			"With --base, a feature or suite the run did not record keeps main's entry, and a\n" +
			"recorded feature keeps the paths confirmed misses added to main's. Only the\n" +
			"feature files and suite files of the working tree keep an entry, so a deleted\n" +
			"one drops out and a nested fixture's recording never joins. With no fragment,\n" +
			"--commit names the run's commit.",
		Example: "  # Join the core and runs partitions' maps with main's\n" +
			"  infraweave-lab maps features -o features.json --base main-maps out/lab/core/features.json out/lab/runs/features.json",
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.Output == "" {
				return ErrNoOutput
			}
			run, err := joinFragments(s.Commit, args)
			if err != nil {
				return err
			}
			base := &selection.Features{Features: map[string]selection.Feature{}}
			if s.Base != "" {
				if base, err = Read(filepath.Join(s.Base, selection.FeaturesFile)); err != nil {
					return err
				}
			}
			var present, suites []string
			if repo.Features != nil {
				if present, err = repo.Features(cmd.Context()); err != nil {
					return fmt.Errorf("%w: %w", ErrRecord, err)
				}
			}
			if repo.Suites != nil {
				if suites, err = repo.Suites(cmd.Context()); err != nil {
					return fmt.Errorf("%w: %w", ErrRecord, err)
				}
			}
			joined := Rebase(run, base, present, suites)
			if err := Write(s.Output, joined); err != nil {
				return err
			}
			recorded := 0
			for name := range joined.Features {
				if _, ok := run.Features[name]; ok {
					recorded++
				}
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "joined %d maps: %d features and %d suites at %s, %d features and %d suites recorded by this run, in %s\n",
				len(args), len(joined.Features), len(joined.CapabilityProfiles), joined.Commit, recorded, len(run.CapabilityProfiles), s.Output)
			return err //nolint:wrapcheck // a write to the caller's writer
		},
	}
	outputFlag(features, "the joined "+selection.FeaturesFile)
	features.Flags().String("commit", "", "Commit the recorded run tested.\n"+
		"Values: a full 40-hex commit hash; every fragment must record it.\n"+
		"Default: the fragments' commit; with no fragment, the command refuses to run without it.\n"+
		"When: in CI, $GITHUB_SHA, so a run that recorded no feature still writes its map.")
	baseFlag(features, selection.FeaturesFile)
	return features
}

// joinFragments joins the fragment files, which must record commit when
// it is set; with none, it returns an empty map of commit.
func joinFragments(commit string, files []string) (*selection.Features, error) {
	if len(files) == 0 {
		if commit == "" {
			return nil, fmt.Errorf("%w: with no fragment, the map's commit", ErrNoCommit)
		}
		return &selection.Features{Schema: selection.Schema, Commit: commit, Features: map[string]selection.Feature{}}, nil
	}
	parts := make([]*selection.Features, 0, len(files))
	for _, file := range files {
		m, err := Read(file)
		if err != nil {
			return nil, err
		}
		parts = append(parts, m)
	}
	run, err := Join(parts...)
	if err != nil {
		return nil, err
	}
	if commit != "" && run.Commit != commit {
		return nil, fmt.Errorf("%w: the fragments record commit %s, not --commit %s", ErrRecord, run.Commit, commit)
	}
	return run, nil
}

func newReads(load func(*cobra.Command) (Settings, error), repo Repository) *cobra.Command {
	reads := &cobra.Command{
		Use:   "reads -o " + selection.ReadsFile + " --commit <commit> [--base <directory>] <recording directory>",
		Short: "Merge the repository reads recorded runs wrote into the read map",
		Long: "reads merges the JSON lines each test binary appends to the directory\n" +
			"INFRAWEAVE_TEST_READS names, one file per binary, into the read map " + selection.ReadsFile + ":\n" +
			"each package directory with the files its tests read outside it and the\n" +
			"directories they walked. Recordings of several runs, such as the unit runs on\n" +
			"three systems and the native run, may share the directory, since each binary's\n" +
			"file has a name of its own. Every tested package of the working tree gets an\n" +
			"entry: what it recorded, or with --base the entry of main's map for a package\n" +
			"whose run Go's test cache replayed, or an empty one; a recording of any other\n" +
			"package, such as a nested fixture module's, and a deleted package drop out. A\n" +
			"line that does not decode, or names a path that is not clean and relative, is\n" +
			"refused.",
		Example: "  # A pull request's maps job, with every run's recordings downloaded into reads/\n" +
			"  infraweave-lab maps reads -o reads.json --commit \"$GITHUB_SHA\" --base main-maps reads/",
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
			m, err := mergeReads(cmd.Context(), repo, args[0], s)
			if err != nil {
				return err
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
	outputFlag(reads, "the read map "+selection.ReadsFile)
	reads.Flags().String("commit", "", "Commit the recorded runs tested, which the map records.\n"+
		"Values: a full 40-hex commit hash; anything else is refused.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always; in CI, the commit the pull request's run tested, $GITHUB_SHA.")
	baseFlag(reads, selection.ReadsFile)
	return reads
}

// mergeReads merges the recordings in dir, then gives every tested
// package its recorded entry, the base's, or an empty one, and drops any
// other.
func mergeReads(ctx context.Context, repo Repository, dir string, s Settings) (*selection.Reads, error) {
	merged, err := repofiles.Merge(dir, s.Commit)
	if err != nil {
		return nil, err //nolint:wrapcheck // repofiles names the recording
	}
	raw, err := json.Marshal(merged)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRecord, err)
	}
	m, err := selection.ParseReads(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRecord, err)
	}
	base := map[string]selection.Read{}
	if s.Base != "" {
		raw, err := os.ReadFile(filepath.Join(s.Base, selection.ReadsFile)) //nolint:gosec // main's maps the caller names
		if err != nil {
			return nil, fmt.Errorf("%w: main's maps: %w", ErrRecord, err)
		}
		b, err := selection.ParseReads(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: main's maps: %w", ErrRecord, err)
		}
		base = b.Reads
	}
	if repo.Tested == nil {
		for d, r := range base {
			if _, ok := m.Reads[d]; !ok {
				m.Reads[d] = r
			}
		}
		return m, nil
	}
	tested, err := repo.Tested(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRecord, err)
	}
	for d := range m.Reads {
		if !slices.Contains(tested, d) {
			delete(m.Reads, d)
		}
	}
	for _, d := range tested {
		if _, ok := m.Reads[d]; ok {
			continue
		}
		r, ok := base[d]
		if !ok {
			r = selection.Read{Files: []string{}, Dirs: []string{}}
		}
		m.Reads[d] = r
	}
	return m, nil
}

func newFetch(load func(*cobra.Command) (Settings, error), repo Repository) *cobra.Command {
	fetch := &cobra.Command{
		Use:   "fetch -o <directory> <commit>",
		Short: "Download the maps of a commit or its newest first parent that has them",
		Long: "fetch downloads, with gh, the selection-maps-<commit> artifact of the commit given\n" +
			"or of the newest of its 50 first parents that has one, as plan finds the maps of a\n" +
			"merge-base, and writes its " + selection.ReadsFile + " and " + selection.FeaturesFile + " into --output, which it\n" +
			"creates. Finding none, or maps of another schema or commit, fails it.",
		Example: "  # main's maps for a pull request's base, which its plan read\n" +
			"  infraweave-lab maps fetch -o main-maps \"$(jq -r .base plan.json)\"",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.Output == "" {
				return ErrNoOutput
			}
			if repo.Fetch == nil {
				return fmt.Errorf("%w: no GitHub to fetch from", ErrRecord)
			}
			m, err := repo.Fetch(cmd.Context(), args[0])
			if err != nil {
				return fmt.Errorf("%w: %w", ErrRecord, err)
			}
			if err := writeMaps(s.Output, m); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "fetched the maps of %s into %s\n", m.Commit, s.Output)
			return err //nolint:wrapcheck // a write to the caller's writer
		},
	}
	fetch.Flags().StringP("output", "o", "", "Directory to write "+selection.ReadsFile+" and "+selection.FeaturesFile+" into.\n"+
		"Values: a path; it is created, and existing maps in it are replaced.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always.")
	return fetch
}

func newPublish(load func(*cobra.Command) (Settings, error)) *cobra.Command {
	publish := &cobra.Command{
		Use:   "publish -o <directory> --commit <commit> [--misses <file>]... <maps directory>",
		Short: "Rekey a landed run's maps to main's commit and join the confirmed misses",
		Long: "publish reads the maps a pull request's run recorded, whose tree main's commit\n" +
			"now holds, and writes them into --output for that commit: both maps' commit, and\n" +
			"each feature's that the run recorded, become --commit. It then joins each\n" +
			"confirmed miss of every --misses file into its feature's entry, adding the paths\n" +
			"changed before the miss; a feature the maps no longer hold is skipped, and\n" +
			"joining a miss the entry already holds changes nothing, so every unexpired misses\n" +
			"file can be passed on each push.",
		Example: "  # The landed run's maps in landed/, every selector-misses artifact in misses/\n" +
			"  infraweave-lab maps publish -o published --commit \"$GITHUB_SHA\" --misses misses/a.json landed",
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
			m, err := selection.Load(args[0])
			if err != nil {
				return fmt.Errorf("%w: %w", ErrRecord, err)
			}
			joined := 0
			Rekey(m, s.Commit)
			features := &selection.Features{Features: m.Features}
			for _, file := range s.Misses {
				o, err := misses.ReadOutput(file)
				if err != nil {
					return err //nolint:wrapcheck // misses names the file
				}
				for _, miss := range o.Misses {
					if len(miss.Paths) > 0 && AddPaths(features, miss.Feature, miss.Paths) {
						joined++
					}
				}
			}
			if err := writeMaps(s.Output, m); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "published the maps of %s in %s, joining %d confirmed misses\n",
				m.Commit, s.Output, joined)
			return err //nolint:wrapcheck // a write to the caller's writer
		},
	}
	publish.Flags().StringP("output", "o", "", "Directory to write the published "+selection.ReadsFile+" and "+selection.FeaturesFile+" into.\n"+
		"Values: a path; it is created, and existing maps in it are replaced.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always.")
	publish.Flags().String("commit", "", "Main's commit the maps are published for.\n"+
		"Values: a full 40-hex commit hash.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always; in CI, the pushed commit, $GITHUB_SHA.")
	publish.Flags().StringSlice("misses", nil, "Misses files whose confirmed misses join their features' entries.\n"+
		"Values: files misses --output wrote; repeat the flag or separate them with commas.\n"+
		"Default: none; the maps are rekeyed alone.\n"+
		"When: in CI, every unexpired selector-misses artifact.")
	return publish
}

// Rekey moves m to commit: its own commit, and that of every feature and
// suite the run at m's commit recorded.
func Rekey(m *selection.Maps, commit string) {
	for name, f := range m.Features {
		if f.Commit == m.Commit {
			f.Commit = commit
			m.Features[name] = f
		}
	}
	for name, st := range m.CapabilityProfiles {
		if st.Commit == m.Commit {
			st.Commit = commit
			m.CapabilityProfiles[name] = st
		}
	}
	m.Commit = commit
}

// writeMaps writes both maps of m into dir, which it creates.
func writeMaps(dir string, m *selection.Maps) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("%w: %w", ErrRecord, err)
	}
	reads := &selection.Reads{Schema: selection.Schema, Commit: m.Commit, Reads: m.Reads}
	raw, err := json.Marshal(reads)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRecord, err)
	}
	if _, err := selection.ParseReads(raw); err != nil {
		return fmt.Errorf("%w: %w", ErrRecord, err)
	}
	if raw, err = evidence.MarshalJSON(reads); err != nil {
		return fmt.Errorf("%w: %w", ErrRecord, err)
	}
	if err := evidence.WritePrivate(filepath.Join(dir, selection.ReadsFile), raw); err != nil {
		return fmt.Errorf("%w: %w", ErrRecord, err)
	}
	return Write(
		filepath.Join(dir, selection.FeaturesFile),
		&selection.Features{Schema: selection.Schema, Commit: m.Commit, Features: m.Features, CapabilityProfiles: m.CapabilityProfiles},
	)
}
