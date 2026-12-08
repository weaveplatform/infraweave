package drift

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan/graph"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan/repo"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// DefaultMaxAge is how much older than the head commit the newest maps
// may be: publish publishes maps for every pull request that lands, so a
// day's gap means landed pull requests stopped leaving a run it can
// publish.
const DefaultMaxAge = 24 * time.Hour

// featuresDir is the directory, relative to the repository, of the feature
// files, whose paths the feature map records relative to test/acceptance.
const (
	acceptanceDir = "test/acceptance"
	featuresDir   = acceptanceDir + "/features"
)

// ErrDrift is returned when the maps are stale or miss a package, feature
// or suite of the head commit.
var ErrDrift = errors.New("selection maps drift")

// Settings are the check's settings.
type Settings struct {
	// Directory holds reads.json and features.json; empty fetches the
	// newest selection-maps artifact of HEAD's first parents.
	Directory string
	// MaxAge is how much older the maps' commit may be than HEAD.
	MaxAge time.Duration
}

// Checker runs the commands a check reads: git, gh, Tested for the tested
// packages and Catalog for the suites and partitions.
type Checker struct {
	Git repo.Git
	GH  func(dir string) selection.GH
	// Tested returns the directories, relative to root, of the packages
	// whose tests the unit and native runs record.
	Tested func(ctx context.Context, root string) ([]string, error)
	// Catalog returns the suites and partitions, which tell the features
	// a pull request partition's run records and the suites that record
	// their own entry.
	Catalog func() (*capabilityprofile.Catalog, error)
	// Dir is a directory in the repository.
	Dir string
}

// Default runs git, gh and go from PATH in the working directory.
func Default() Checker {
	return Checker{Git: repo.Command, GH: selection.Command, Tested: TestedDirs, Catalog: capabilityprofile.Load, Dir: "."}
}

// TestedDirs lists the module at root and returns the directories of its
// packages with TestUnit tests or a TestAcc other than TestAccFeatures.
func TestedDirs(ctx context.Context, root string) ([]string, error) {
	g, err := graph.Load(ctx, graph.Go, root)
	if err != nil {
		return nil, fmt.Errorf("tested packages: %w", err)
	}
	var dirs []string
	for _, p := range g.Packages() {
		if p.Unit || p.Acc {
			dirs = append(dirs, p.Dir)
		}
	}
	return dirs, nil
}

// Result is what a check found.
type Result struct {
	Head, Maps string
	// Age is how much older the maps' commit is than the head's.
	Age time.Duration
	// Packages, Features and Suites are the head's tested packages,
	// features with a pull request partition's scenario, and suites that
	// record their own entry, that the maps have no entry for.
	Packages, Features, Suites []string
}

// Problems lists what makes the maps drift beyond maxAge.
func (r *Result) Problems(maxAge time.Duration) []string {
	var out []string
	if r.Age > maxAge {
		out = append(out, fmt.Sprintf("the maps at %s are %s older than the head %s, beyond %s", r.Maps, r.Age, r.Head, maxAge))
	}
	for _, p := range r.Packages {
		out = append(out, "reads.json has no entry for the tested package "+p)
	}
	for _, f := range r.Features {
		out = append(out, "features.json has no entry for "+f)
	}
	for _, st := range r.Suites {
		out = append(out, "features.json has no entry for the suite "+st)
	}
	return out
}

// Check compares the newest maps with HEAD.
func (c Checker) Check(ctx context.Context, s Settings) (*Result, error) {
	r, err := repo.Open(ctx, c.Git, c.Dir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDrift, err)
	}
	head, err := r.Resolve(ctx, "HEAD")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDrift, err)
	}
	var m *selection.Maps
	if s.Directory != "" {
		m, err = selection.Load(s.Directory)
	} else {
		var commits []string
		if commits, err = r.FirstParents(ctx, head, selection.Window); err == nil {
			m, err = selection.Fetch(ctx, c.GH(r.Root), commits)
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDrift, err)
	}
	res := &Result{Head: head, Maps: m.Commit}
	headTime, err := c.commitTime(ctx, r.Root, head)
	if err != nil {
		return nil, err
	}
	mapsTime, err := c.commitTime(ctx, r.Root, m.Commit)
	if err != nil {
		return nil, err
	}
	res.Age = headTime.Sub(mapsTime)
	dirs, err := c.Tested(ctx, r.Root)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDrift, err)
	}
	for _, d := range dirs {
		if _, ok := m.Reads[d]; !ok {
			res.Packages = append(res.Packages, d)
		}
	}
	catalog, err := c.Catalog()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDrift, err)
	}
	features, suites, err := plan.Mapped(r.Root, catalog)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDrift, err)
	}
	for _, f := range features {
		if _, ok := m.Features[f]; !ok {
			res.Features = append(res.Features, f)
		}
	}
	for _, st := range suites {
		if _, ok := m.CapabilityProfiles[st]; !ok {
			res.Suites = append(res.Suites, st)
		}
	}
	slices.Sort(res.Packages)
	return res, nil
}

func (c Checker) commitTime(ctx context.Context, root, commit string) (time.Time, error) {
	out, err := c.Git(ctx, root, "show", "-s", "--format=%ct", commit, "--")
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: the time of %s: %w", ErrDrift, commit, err)
	}
	secs, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return time.Time{}, fmt.Errorf("%w: the time of %s: %w", ErrDrift, commit, err)
	}
	return time.Unix(secs, 0), nil
}

// FeatureFiles are the feature files under root, relative to
// test/acceptance, in walk order.
func FeatureFiles(root string) ([]string, error) {
	base := filepath.Join(root, filepath.FromSlash(acceptanceDir))
	var out []string
	err := filepath.WalkDir(filepath.Join(root, filepath.FromSlash(featuresDir)), func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || filepath.Ext(file) != ".feature" {
			return nil
		}
		rel, err := filepath.Rel(base, file)
		if err != nil {
			return err //nolint:wrapcheck // wrapped below
		}
		out = append(out, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("%w: the feature files: %w", ErrDrift, err)
	}
	return out, nil
}

// Write prints the result and its problems.
func (r *Result) Write(w io.Writer, maxAge time.Duration) error {
	var b strings.Builder
	fmt.Fprintf(&b, "### Selection map drift\n\nhead %s, maps %s, %s older.\n", r.Head, r.Maps, r.Age)
	problems := r.Problems(maxAge)
	if len(problems) == 0 {
		b.WriteString("The maps are current and cover every tested package, recorded feature and recorded suite.\n")
	}
	for _, p := range problems {
		fmt.Fprintf(&b, "- %s\n", p)
	}
	if _, err := io.WriteString(w, b.String()); err != nil {
		return fmt.Errorf("print the check: %w", err)
	}
	return nil
}

// NewCommand returns maps check; load reads its settings.
func NewCommand(load func(*cobra.Command) (Settings, error), c Checker) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "check",
		Short: "Fail when main's newest selection maps are stale or miss a package, feature or suite",
		Long: "check fetches the newest selection-maps artifact of HEAD or its first parents, or\n" +
			"reads --directory, and fails when the maps' commit is more than --max-age older\n" +
			"than HEAD, when a package of HEAD with TestUnit or native TestAcc tests has no\n" +
			"entry in reads.json, or when features.json has no entry for a feature file of\n" +
			"HEAD with a scenario in a pull request partition or for a suite that runs on\n" +
			"the runner against a deployment. A feature that runs only in labs needs none.\n" +
			"It prints what it compared and each problem as Markdown for the job summary.\n" +
			"It runs git, go list and gh, and writes nothing.",
		Example: "  # The check publish runs on main\n" +
			"  infraweave-lab maps check\n\n" +
			"  # Check maps you downloaded\n" +
			"  infraweave-lab maps check --directory selection-maps",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.MaxAge <= 0 {
				s.MaxAge = DefaultMaxAge
			}
			res, err := c.Check(cmd.Context(), s)
			if err != nil {
				return err
			}
			if err := res.Write(cmd.OutOrStdout(), s.MaxAge); err != nil {
				return err
			}
			if n := len(res.Problems(s.MaxAge)); n > 0 {
				return fmt.Errorf("%w: %d problems", ErrDrift, n)
			}
			return nil
		},
	}
	cmd.Flags().String("directory", "", "Directory holding the selection maps reads.json and features.json.\n"+
		"Values: a directory.\n"+
		"Default: none; check fetches the newest selection-maps-<commit> artifact of HEAD\n"+
		"or its first parents with gh.\n"+
		"When: to check maps you recorded or downloaded.")
	cmd.Flags().Duration("max-age", DefaultMaxAge, "How much older than HEAD the maps' commit may be.\n"+
		"Values: a Go duration, such as 24h or 36h.\n"+
		"When: to tolerate a longer gap, such as after a quiet weekend.")
	return cmd
}
