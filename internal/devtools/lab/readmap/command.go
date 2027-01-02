package readmap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// ErrRecord is returned for a read map that cannot be built, fetched or
// written.
var ErrRecord = errors.New("read map")

// Settings are the maps commands' settings, the maps section of
// infraweave-lab's configuration.
type Settings struct {
	// Output is the file the merged read map is written to, for maps
	// fetch and maps publish the directory it is written into, and for
	// maps landed the file its outputs are appended to.
	Output string `mapstructure:"output"`
	// Commit is the commit the recorded runs tested, which the read map
	// names, or for maps publish and maps landed the main commit it
	// publishes for.
	Commit string `mapstructure:"commit"`
	// Base is the directory of main's read map the run's test selection read, which
	// maps reads joins with the run's recordings.
	Base string `mapstructure:"base"`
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
	// Catalogue returns the IDs of the tree's capability profiles and
	// parallel job partitions, which name the recording jobs that run
	// the features' test binary.
	Catalogue func(ctx context.Context) ([]string, error)
	// Fetch returns the read map of the record of commit, or of the newest
	// of its first parents that has one, as test selection finds it.
	Fetch func(ctx context.Context, commit string) (*selection.Maps, error)
	// Landed returns the record of the pull-request run that tested the
	// tree of commit, or nil when none did.
	Landed func(ctx context.Context, commit string) (*selection.Record, error)
	// Wait is what maps wait reads GitHub and the clock through.
	Wait WaitTools
}

// ErrNoOutput is returned when a maps subcommand names no file to write.
var ErrNoOutput = errors.New("maps: --output names no file")

// NewCommand returns the maps command with its reads, fetch, landed and
// publish subcommands; load reads their settings and repo the repository
// they build for.
func NewCommand(load func(*cobra.Command) (Settings, error), repo Repository) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "maps",
		Short: "Build the read map the test selection reads",
		Long: "maps builds the read map, " + selection.ReadsFile + ", that infraweave-lab select-tests reads to choose\n" +
			"what a change runs. Each pull request's run merges what its tests recorded with\n" +
			"main's read map for what Go's test cache replayed into the read map a commit's\n" +
			"selection-maps artifact carries, and main publishes the landed run's; test selection uses\n" +
			"the read map at a pull request's merge-base, or the newest older one, and runs\n" +
			"everything when none exists.",
		Example: "  # Merge the reads the unit and native runs recorded with main's\n" +
			"  infraweave-lab maps reads -o reads.json --commit \"$GITHUB_SHA\" --base main-maps reads/",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(newReads(load, repo), newFetch(load, repo), newLanded(load, repo), newPublish(load), newWait(load, repo.Wait))
	return cmd
}

// ErrNoCommit is returned when a maps subcommand that needs a commit names
// none.
var ErrNoCommit = errors.New("maps: --commit names no commit")

func newReads(load func(*cobra.Command) (Settings, error), repo Repository) *cobra.Command {
	reads := &cobra.Command{
		Use:   "reads -o " + selection.ReadsFile + " --commit <commit> [--base <directory>] <recording directory>",
		Short: "Merge the repository reads recorded runs wrote into the read map",
		Long: "reads merges the JSON lines each test binary appends to the directory\n" +
			"INFRAWEAVE_TEST_READS names, one file per binary, into the read map " + selection.ReadsFile + ":\n" +
			"each package directory with the files its tests read outside it and the\n" +
			"directories they walked, by source, the recording job that read them, and as\n" +
			"their union. The recording directory holds one subdirectory per recording\n" +
			"job's reads- artifact: reads-unit-<runner label> for unit-linux, unit-darwin\n" +
			"and unit-windows, reads-local-machine-go-acceptance-packages for\n" +
			"go-acceptance-packages, and reads-<capability profile or\n" +
			"parallel job partition ID with - for /> for that ID; any other entry is refused. Every tested\n" +
			"package of the working tree gets an entry: for each source, what the run\n" +
			"recorded under it, or with --base main's entry for that source, which a source\n" +
			"whose tests Go's test cache replayed or that did not run keeps; a recording of\n" +
			"any other package, such as a nested fixture module's, and a deleted package\n" +
			"drop out. A line that does not decode, or names a path that is not clean and\n" +
			"relative, is refused.",
		Example: "  # A pull request's maps job, with each reads- artifact downloaded into its own directory under reads/\n" +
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
	reads.Flags().StringP("output", "o", "", "File to write the read map "+selection.ReadsFile+" to.\n"+
		"Values: a path; its directory must exist, and an existing file is replaced.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always, naming the file the selection-maps artifact uploads.")
	reads.Flags().String("commit", "", "Commit the recorded runs tested, which the map records.\n"+
		"Values: a full 40-hex commit hash; anything else is refused.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always; in CI, the commit the pull request's run tested, $GITHUB_SHA.")
	reads.Flags().String("base", "", "Directory of main's read map that the run's test selection read, whose "+selection.ReadsFile+" fills in\n"+
		"what the run did not record.\n"+
		"Values: a directory holding "+selection.ReadsFile+", as maps fetch writes it.\n"+
		"Default: none; the map holds what the run recorded alone.\n"+
		"When: in CI, whenever the test selection read a read map.")
	return reads
}

// The recording jobs whose names do not come from the catalogue: the unit
// jobs, by the runner label in their reads- artifact's name, and the
// go-acceptance-packages job.
var fixedSources = map[string]string{
	ArtifactPrefix + "unit-ubuntu-latest":                   "unit-linux",
	ArtifactPrefix + "unit-macos-latest":                    "unit-darwin",
	ArtifactPrefix + "unit-windows-latest":                  "unit-windows",
	ArtifactPrefix + "local-machine-go-acceptance-packages": "go-acceptance-packages",
}

// ArtifactPrefix starts the name of every recording job's artifact: the
// name of its cover- artifact with reads- for cover-.
const ArtifactPrefix = "reads-"

// ErrUnknownRecording is returned for a recording directory that names no
// recording job.
var ErrUnknownRecording = errors.New("maps: recording directory names no recording job")

// sourceNames maps the name of each recording job's directory to its
// source: the fixed ones, and reads-<ID with - for /> for each of ids. An
// artifact name may not hold "/" and the IDs hold "-", so a name resolves
// by exact match, and two IDs of one name are refused rather than guessed
// between.
func sourceNames(ids []string) (map[string]string, error) {
	out := maps.Clone(fixedSources)
	for _, id := range ids {
		name := ArtifactPrefix + strings.ReplaceAll(id, "/", "-")
		if _, ok := fixedSources[name]; ok {
			continue
		}
		if other, ok := out[name]; ok && other != id {
			return nil, fmt.Errorf("%w: %s and %s both record as %s", ErrRecord, other, id, name)
		}
		out[name] = id
	}
	return out, nil
}

// recordings merges each subdirectory of dir, one per recording job's
// artifact, into what that job recorded, by source. Any other entry of dir
// is refused: recordings of several jobs merged into one directory could
// not be told apart.
func recordings(ctx context.Context, repo Repository, dir, commit string) (map[string]map[string]repofiles.Paths, error) {
	var ids []string
	if repo.Catalogue != nil {
		var err error
		if ids, err = repo.Catalogue(ctx); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrRecord, err)
		}
	}
	names, err := sourceNames(ids)
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRecord, err)
	}
	out := map[string]map[string]repofiles.Paths{}
	for _, e := range entries {
		source, ok := names[e.Name()]
		if !ok || !e.IsDir() {
			return nil, fmt.Errorf("%w: %s in %s; each entry is a directory reads-<recording job>", ErrUnknownRecording, e.Name(), dir)
		}
		m, err := repofiles.Merge(filepath.Join(dir, e.Name()), commit)
		if err != nil {
			return nil, err //nolint:wrapcheck // repofiles names the recording
		}
		out[source] = m.Reads
	}
	return out, nil
}

// mergeReads gives every tested package, for each source, what the run
// recorded under that source or else the base's entry for it, and drops
// any other package. A test binary that runs, runs all its tests, and a
// selected parallel job partition runs whole, so a source's recording
// replaces its base entry; a source that recorded nothing for a package,
// because Go's test cache replayed it or its job did not run, keeps the
// base's.
func mergeReads(ctx context.Context, repo Repository, dir string, s Settings) (*selection.Reads, error) {
	recorded, err := recordings(ctx, repo, dir, s.Commit)
	if err != nil {
		return nil, err
	}
	base := map[string]selection.Read{}
	if s.Base != "" {
		raw, err := os.ReadFile(filepath.Join(s.Base, selection.ReadsFile)) //nolint:gosec // main's read map the caller names
		if err != nil {
			return nil, fmt.Errorf("%w: main's read map: %w", ErrRecord, err)
		}
		b, err := selection.ParseReads(raw)
		if err != nil {
			return nil, fmt.Errorf("%w: main's read map: %w", ErrRecord, err)
		}
		base = b.Reads
	}
	var packages []string
	if repo.Tested == nil {
		set := map[string]bool{}
		for d := range base {
			set[d] = true
		}
		for _, m := range recorded {
			for d := range m {
				set[d] = true
			}
		}
		packages = slices.Collect(maps.Keys(set))
	} else if packages, err = repo.Tested(ctx); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRecord, err)
	}
	out := &selection.Reads{Schema: selection.Schema, Commit: s.Commit, Reads: map[string]selection.Read{}}
	for _, d := range packages {
		sources := map[string]selection.Source{}
		for name, src := range base[d].Sources {
			sources[name] = src
		}
		for name, m := range recorded {
			if p, ok := m[d]; ok {
				sources[name] = selection.Source{Files: p.Files, Dirs: p.Dirs}
			}
		}
		out.Reads[d] = selection.Union(sources)
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRecord, err)
	}
	if _, err := selection.ParseReads(raw); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRecord, err)
	}
	return out, nil
}

func newFetch(load func(*cobra.Command) (Settings, error), repo Repository) *cobra.Command {
	fetch := &cobra.Command{
		Use:   "fetch -o <directory> <commit>",
		Short: "Download the read map of a commit or its newest first parent that has one",
		Long: "fetch downloads, with gh, the read map of the record of the commit given, or of\n" +
			"the newest of its 50 first parents that has one, as test selection finds the read map of a\n" +
			"merge-base, and writes its " + selection.ReadsFile + " into --output, which it creates. A\n" +
			"commit's record is the selection-maps-<commit> artifact main published, or, before\n" +
			"the publish workflow finishes, the one the landed pull request's run uploaded for\n" +
			"its merge commit of the same tree, rekeyed to the commit. Finding none, or an\n" +
			"artifact of another schema or commit or holding any other file, fails it.",
		Example: "  # main's read map for a pull request's base, which its test selection read\n" +
			"  infraweave-lab maps fetch -o main-maps \"$(jq -r .base test-selection.json)\"",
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
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "fetched the read map of %s into %s\n", m.Commit, s.Output)
			return err //nolint:wrapcheck // a write to the caller's writer
		},
	}
	fetch.Flags().StringP("output", "o", "", "Directory to write "+selection.ReadsFile+" into.\n"+
		"Values: a path; it is created, and an existing read map in it is replaced.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always.")
	return fetch
}

func newLanded(load func(*cobra.Command) (Settings, error), repo Repository) *cobra.Command {
	landed := &cobra.Command{
		Use:   "landed --commit <commit> --output <file>",
		Short: "Find the pull-request run that tested the tree a main commit holds",
		Long: "landed finds, with gh, the successful pull-request run of the quality gate of the\n" +
			"pull request that landed as --commit whose test selection artifact names a merge commit with\n" +
			"--commit's tree, and appends run=<run id>, merge=<merge commit> and\n" +
			"packs=<true or false> to --output, as the publish workflow's outputs, for that\n" +
			"workflow to publish the run's selection-maps and coverage-baseline artifacts and\n" +
			"its Go cache packs under --commit. A run whose test selection was not due to record the read\n" +
			"map or the coverage uploads no such artifact; --commit's tree then has what its\n" +
			"first parent's record holds, and landed appends maps-from=<parent> or\n" +
			"baseline-from=<parent> for the workflow to fetch and republish. packs is false\n" +
			"when the run ran only the packages that read a changed file, which packs no\n" +
			"cache. A commit no pull request landed, or whose pull request no successful run\n" +
			"tested on that tree, as one merged behind main or with a red run, or whose run\n" +
			"lacks an artifact it was due to upload, appends nothing, says so and exits 0: the\n" +
			"publish workflow then runs the gate on --commit, which records it. A failed lookup\n" +
			"exits 1.",
		Example: "  # The publish workflow's find job\n" +
			"  infraweave-lab maps landed --commit \"$GITHUB_SHA\" --output \"$GITHUB_OUTPUT\"",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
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
			if repo.Landed == nil {
				return fmt.Errorf("%w: no GitHub to look the run up in", ErrRecord)
			}
			rec, err := repo.Landed(cmd.Context(), s.Commit)
			if err != nil {
				return fmt.Errorf("%w: %w", ErrRecord, err)
			}
			if rec == nil {
				_, err = fmt.Fprintf(cmd.OutOrStdout(),
					"No successful pull-request run tested the tree of %s. Nothing of a pull request's run is published: the gate runs on it.\n", s.Commit)
				return err //nolint:wrapcheck // a write to the caller's writer
			}
			if err := appendOutputs(s.Output, rec); err != nil {
				return err
			}
			_, err = fmt.Fprint(cmd.OutOrStdout(), publishing(s.Commit, rec))
			return err //nolint:wrapcheck // a write to the caller's writer
		},
	}
	landed.Flags().String("commit", "", "Main commit to find the landed run of.\n"+
		"Values: a full 40-hex commit hash.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always; in CI, the pushed commit, $GITHUB_SHA.")
	landed.Flags().StringP("output", "o", "", "File to append run=, merge=, packs= and any maps-from= and baseline-from= to.\n"+
		"Values: a path; it is created when missing, and its lines are kept.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always; in CI, $GITHUB_OUTPUT.")
	return landed
}

// publishing says what the publish workflow publishes for commit from rec,
// naming the ancestor each artifact the run did not upload comes from.
func publishing(commit string, rec *selection.Record) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Publishing for %s what run %d recorded at %s, of the same tree.\n", commit, rec.Run, rec.Merge)
	for _, a := range []struct {
		what string
		from string
	}{{"read map", rec.Maps.From}, {"coverage baseline", rec.Baseline.From}} {
		if a.from != "" {
			fmt.Fprintf(&b, "The run recorded no %s: republishing %s's, the record of its first parent.\n", a.what, a.from)
		}
	}
	if !rec.Packs {
		b.WriteString("The run packed no Go cache: main's caches stay as they are.\n")
	}
	return b.String()
}

// appendOutputs appends the run, merge commit and packs of rec, and the
// commit each artifact comes from when it is an ancestor's, to file as
// key=value lines, the GitHub Actions output format.
func appendOutputs(file string, rec *selection.Record) error {
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // the output file the caller names
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRecord, err)
	}
	lines := fmt.Sprintf("run=%d\nmerge=%s\npacks=%t\n", rec.Run, rec.Merge, rec.Packs)
	if rec.Maps.From != "" {
		lines += "maps-from=" + rec.Maps.From + "\n"
	}
	if rec.Baseline.From != "" {
		lines += "baseline-from=" + rec.Baseline.From + "\n"
	}
	_, err = io.WriteString(f, lines)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRecord, err)
	}
	return nil
}

func newPublish(load func(*cobra.Command) (Settings, error)) *cobra.Command {
	publish := &cobra.Command{
		Use:   "publish -o <directory> --commit <commit> <maps directory>",
		Short: "Rekey a landed run's read map to main's commit",
		Long: "publish reads the read map a pull request's run recorded, whose tree main's\n" +
			"commit now holds, and writes it into --output for that commit: its commit\n" +
			"becomes --commit.",
		Example: "  # The landed run's read map in landed/\n" +
			"  infraweave-lab maps publish -o published --commit \"$GITHUB_SHA\" landed",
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
			selection.Rekey(m, s.Commit)
			if err := writeMaps(s.Output, m); err != nil {
				return err
			}
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "published the read map of %s in %s\n", m.Commit, s.Output)
			return err //nolint:wrapcheck // a write to the caller's writer
		},
	}
	publish.Flags().StringP("output", "o", "", "Directory to write the published "+selection.ReadsFile+" into.\n"+
		"Values: a path; it is created, and an existing read map in it is replaced.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always.")
	publish.Flags().String("commit", "", "Main's commit the read map is published for.\n"+
		"Values: a full 40-hex commit hash.\n"+
		"Default: none; the command refuses to run without it.\n"+
		"When: always; in CI, the pushed commit, $GITHUB_SHA.")
	return publish
}

// writeMaps writes the read map m into dir, which it creates, refusing one
// the test selection could not read back.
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
	return nil
}
