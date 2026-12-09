package plan

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	tagexpressions "github.com/cucumber/tag-expressions/go/v6"
	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan/graph"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan/repo"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// Mainline is the revision whose merge-base with HEAD is the default base.
const Mainline = "origin/main"

// SettingKey is the flag annotation that names a flag's setting key, so
// --base binds plan.base, which INFRAWEAVE_LAB_PLAN_BASE also sets. A flag
// without it is no setting.
const SettingKey = "infraweave-lab/setting"

// The output formats.
const (
	FormatJSON = "json"
	FormatText = "text"
)

// ErrFormat is returned for a --format other than json and text.
var ErrFormat = errors.New("format")

// Settings are plan's settings, the plan section of infraweave-lab's
// configuration.
type Settings struct {
	// Base is the revision to diff from; empty is the merge-base of HEAD
	// and Mainline.
	Base string `mapstructure:"base"`
	// Head is the commit to plan, which must be the one checked out; empty
	// plans the working tree.
	Head string `mapstructure:"head"`
	// Maps is a directory holding reads.json and features.json; empty
	// fetches the selection-maps artifact.
	Maps string `mapstructure:"maps"`
	// Format is json or text.
	Format string `mapstructure:"format"`
	// Measure is the settings of plan measure.
	Measure MeasureSettings `mapstructure:"measure"`
}

// MeasureSettings are plan measure's own settings; it shares Head and Maps
// with plan.
type MeasureSettings struct {
	// Commits is how many product commits to replay.
	Commits int `mapstructure:"commits"`
}

// Planner runs the commands a plan reads: git, go and gh. The suite
// catalog is the embedded one unless Catalog replaces it.
type Planner struct {
	Git     repo.Git
	Go      graph.Runner
	GH      func(dir string) selection.GH
	Catalog func() (*capabilityprofile.Catalog, error)
	// Dir is a directory in the repository; empty is the working directory.
	Dir string
}

// Default runs git, go and gh from PATH against the embedded suite files.
func Default() Planner {
	return Planner{Git: repo.Command, Go: graph.Go, GH: selection.Command, Catalog: capabilityprofile.Load, Dir: "."}
}

// NewCommand returns the plan command; load reads its settings.
func NewCommand(load func(*cobra.Command) (Settings, error), pl Planner) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Print the features, suites, images, FIPS shards and Go jobs a change selects",
		Long: "plan diffs the working tree, or --head, against the merge-base of HEAD and " + Mainline + ",\n" +
			"or --base, and prints what the change selects, each entry with its reasons: the\n" +
			"acceptance features by partition, the runner-local suites, the images, and\n" +
			"whether the FIPS shards run, which a change to a package that imports crypto\n" +
			"selects, and which Go jobs run: tests (unit and native), build (cross-compile\n" +
			"and govulncheck), lint and workers (the worker image and chart), each when one\n" +
			"of its inputs changed. Which packages the tests run again is not in the plan:\n" +
			"Go's test cache restored from main decides that. It reads the selection maps of\n" +
			"the base, or of the newest of its first parents that has them, to learn which\n" +
			"packages each feature covers and which files each package's tests read.\n\n" +
			"A change it cannot attribute selects everything rather than nothing, naming the\n" +
			"rule: base or head that does not resolve, a path that forces everything (go.mod,\n" +
			"the Makefile, the workflows, the suite files, the selector itself), a go list\n" +
			"failure, a feature it cannot place, or maps it cannot load. None of these is an\n" +
			"error: plan fails only outside a repository or when the suite files do not load.\n\n" +
			"plan runs git and go list, and gh to fetch the maps unless --maps names them. It\n" +
			"writes nothing and provisions nothing. --explain prints the chain of reasons for\n" +
			"one feature, suite, image, the FIPS shards, a Go job or a changed path instead\n" +
			"of the plan.",
		Example: "  # The plan for the working tree against origin/main, for a reader\n" +
			"  infraweave-lab plan --format text\n\n" +
			"  # Why does this change select the stack destroy feature?\n" +
			"  infraweave-lab plan --explain features/stacks/destroy.feature\n\n" +
			"  # CI: a pull request's head against its merge-base, with maps already downloaded\n" +
			"  infraweave-lab plan --head \"$GITHUB_SHA\" --maps selection-maps > plan.json",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.Format != FormatJSON && s.Format != FormatText {
				return fmt.Errorf("%w %q is neither %s nor %s", ErrFormat, s.Format, FormatJSON, FormatText)
			}
			p, err := pl.Plan(cmd.Context(), s)
			if err != nil {
				return err
			}
			if explain, _ := cmd.Flags().GetString("explain"); explain != "" {
				return p.Explain(cmd.OutOrStdout(), explain)
			}
			if s.Format == FormatText {
				return p.WriteText(cmd.OutOrStdout())
			}
			return p.WriteJSON(cmd.OutOrStdout())
		},
	}
	setting := func(name, value, usage string) {
		cmd.Flags().String(name, value, usage)
		_ = cmd.Flags().SetAnnotation(name, SettingKey, []string{"plan." + name})
	}
	setting("base", "", "Revision to diff from.\n"+
		"Values: any revision git resolves: a commit, a branch or a tag. One that does not\n"+
		"resolve selects everything, with rule base.\n"+
		"Default: the merge-base of HEAD and "+Mainline+".\n"+
		"When: to plan against something other than main, such as a stacked branch's\n"+
		"parent.")
	setting("head", "", "Commit to plan. go list reads the checked-out packages, so it must be HEAD.\n"+
		"Values: a revision that resolves to the checked-out commit; any other selects\n"+
		"everything, with rule head.\n"+
		"Default: the working tree, uncommitted changes included.\n"+
		"When: in CI, so the plan names the commit it planned rather than worktree.")
	setting("maps", "", "Directory holding the selection maps reads.json and features.json.\n"+
		"Values: a directory. Maps that do not load select everything, with rule maps.\n"+
		"Default: none; plan fetches the selection-maps-<commit> artifact with gh for the\n"+
		"base, or the newest of its first parents that has one.\n"+
		"When: offline, in CI after downloading the artifact, or to try maps you recorded.")
	setting("format", FormatJSON, "Output format.\n"+
		"Values: json prints the plan, schema "+strconv.Itoa(Schema)+", for CI to fan out from; text prints the\n"+
		"same entries and reasons for a reader.\n"+
		"When: text at a terminal, json in CI.")
	cmd.Flags().String("explain", "", "Print the chain of reasons behind one entry instead of the plan.\n"+
		"Values: a feature, relative to test/acceptance or to the repository; a capability\n"+
		"profile; an image; fips, for the FIPS shards; or any other path, for every entry a\n"+
		"change to it selected.\n"+
		"Default: none; the plan prints.\n"+
		"When: to learn why a change selects something. It is no setting, so no variable\n"+
		"or file key sets it.")
	cmd.AddCommand(newMeasure(load, pl))
	return cmd
}

// DefaultMeasureCommits is how many product commits plan measure replays
// unless told otherwise.
const DefaultMeasureCommits = 30

// newMeasure returns plan measure: the plan replayed over the last product
// commits of the head, as the table of docs/implementation/selection-measurement.md.
func newMeasure(load func(*cobra.Command) (Settings, error), pl Planner) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "measure",
		Short: "Print what the plan selects for each of the last product commits, as a markdown table",
		Long: "measure replays the last --commits product commits of the first-parent history of\n" +
			"--head against the checked-out import graph and one set of maps, and prints, as\n" +
			"markdown, how many features, parallel job partitions and capability profiles the\n" +
			"plan selects for each commit's product paths, how many features run if selection\n" +
			"stops at the parallel job partition, and whether the medians pass the threshold\n" +
			"the table states. A product path is a source of a package in api, or under cmd,\n" +
			"pkg or internal and outside internal/devtools.\n\n" +
			"measure fails rather than print a table when a run-everything rule applies to the\n" +
			"repository itself: go list fails, a feature cannot be placed, or the maps cannot\n" +
			"be loaded. It runs git and go list, and gh to fetch the maps unless --maps names\n" +
			"them. It writes nothing but the table to standard output.",
		Example: "  # The table committed as docs/implementation/selection-measurement.md\n" +
			"  infraweave-lab plan measure --commits 30 > docs/implementation/selection-measurement.md\n\n" +
			"  # Offline, with maps already downloaded\n" +
			"  infraweave-lab plan measure --maps selection-maps",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			m, err := pl.Measure(cmd.Context(), s, s.Measure.Commits)
			if err != nil {
				return err
			}
			return m.WriteMarkdown(cmd.OutOrStdout())
		},
	}
	setting := func(name, key string) {
		_ = cmd.Flags().SetAnnotation(name, SettingKey, []string{key})
	}
	cmd.Flags().Int("commits", DefaultMeasureCommits, "How many product commits to replay.\n"+
		"Values: a number of at least 1. The table has fewer rows when fewer product\n"+
		"commits are among the last 400 first parents of --head.\n"+
		"Default: 30.\n"+
		"When: to widen or narrow the sample the threshold is judged on.")
	setting("commits", "plan.measure.commits")
	cmd.Flags().String("head", "", "Commit whose first parents are replayed. go list reads the checked-out packages,\n"+
		"so it must be HEAD.\n"+
		"Values: a revision that resolves to the checked-out commit; any other fails.\n"+
		"Default: HEAD.\n"+
		"When: in CI, so the table names the commit it measured.")
	setting("head", "plan.head")
	cmd.Flags().String("maps", "", "Directory holding the selection maps reads.json and features.json.\n"+
		"Values: a directory. Maps that do not load fail the command.\n"+
		"Default: none; measure fetches the selection-maps-<commit> artifact with gh for the\n"+
		"merge-base of HEAD and "+Mainline+", or the newest of its first parents that has one.\n"+
		"When: offline, or to measure maps you recorded.")
	setting("maps", "plan.maps")
	return cmd
}

// Plan plans the change s names. Only a directory outside a repository
// or unreadable suite files fail it: whatever else the plan cannot
// establish selects everything.
func (pl Planner) Plan(ctx context.Context, s Settings) (*Plan, error) {
	in, r, head, err := pl.load(ctx, s)
	if err != nil {
		return nil, err
	}
	if in.revision == nil {
		changed, err := r.Changed(ctx, in.base, head)
		if err != nil {
			in.revision = &Everything{Rule: RuleBase, Detail: err.Error()}
		} else {
			in.changed, in.rootChanged = changed.Paths, changed.Root
		}
	}
	if in.revision == nil && pathRule(in.changed) == nil && in.goList == nil && in.featErr == nil {
		pl.loadMaps(ctx, r, s, &in)
		if s.Maps == "" {
			sinceMaps(ctx, r, head, &in)
		}
	}
	return choose(in)
}

// load reads what a plan and a measurement both start from: the capability
// profile catalogue, the repository, the resolved revisions, the import
// graph and the features. What it cannot establish is left in the input as
// the rule that selects everything; only unreadable suite files and a
// directory outside a repository fail it. It returns the repository and the
// head commit to diff, or "" for the working tree.
func (pl Planner) load(ctx context.Context, s Settings) (input, *repo.Repo, string, error) {
	catalog, err := pl.Catalog()
	if err != nil {
		return input{}, nil, "", fmt.Errorf("suite files: %w", err)
	}
	r, err := repo.Open(ctx, pl.Git, pl.Dir)
	if err != nil {
		return input{}, nil, "", fmt.Errorf("plan: %w", err)
	}
	in := input{catalog: catalog, head: "worktree"}
	head := pl.revisions(ctx, r, s, &in)
	if g, err := graph.Load(ctx, pl.Go, r.Root); err != nil {
		in.goList = &Everything{Rule: RuleGoList, Detail: err.Error()}
	} else {
		in.graph = g
	}
	if fs, err := readFeatures(r.Root, catalog.Placement()); err != nil {
		in.featErr = &Everything{Rule: RuleFeatures, Detail: err.Error()}
	} else if err := checkTags(catalog); err != nil {
		in.featErr = &Everything{Rule: RuleFeatures, Detail: err.Error()}
	} else {
		in.features = fs
	}
	return in, r, head, nil
}

// sinceMaps diffs from the commit of fetched maps older than the base: a
// commit between them landed without publishing, so the maps and the
// baseline describe none of its changes, and the plan selects for them as
// for its own.
func sinceMaps(ctx context.Context, r *repo.Repo, head string, in *input) {
	if in.maps == nil || in.maps.Commit == in.base {
		return
	}
	changed, err := r.Changed(ctx, in.maps.Commit, head)
	if err != nil {
		in.revision = &Everything{Rule: RuleBase, Detail: err.Error()}
		return
	}
	in.base, in.changed, in.rootChanged = in.maps.Commit, changed.Paths, changed.Root
}

// revisions resolves the base and head into in, setting the base or head
// rule when one does not resolve, and returns the head commit to diff, or
// "" for the working tree.
func (pl Planner) revisions(ctx context.Context, r *repo.Repo, s Settings, in *input) string {
	if s.Base == "" {
		in.base = "merge-base of HEAD and " + Mainline
		mb, err := r.MergeBase(ctx, "HEAD", Mainline)
		if err != nil {
			in.revision = &Everything{Rule: RuleBase, Detail: err.Error()}
		} else {
			in.base = mb
		}
	} else {
		in.base = s.Base
		c, err := r.Resolve(ctx, s.Base)
		if err != nil {
			in.revision = &Everything{Rule: RuleBase, Detail: err.Error()}
		} else {
			in.base = c
		}
	}
	if s.Head == "" {
		return ""
	}
	in.head = s.Head
	c, err := r.Resolve(ctx, s.Head)
	checkedOut, headErr := r.Resolve(ctx, "HEAD")
	switch {
	case err != nil:
		in.revision = cmpRule(in.revision, &Everything{Rule: RuleHead, Detail: err.Error()})
	case headErr != nil || c != checkedOut:
		in.revision = cmpRule(in.revision, &Everything{Rule: RuleHead, Detail: fmt.Sprintf("--head %s is not the checked-out commit, whose packages go list reads", s.Head)})
	default:
		in.head = c
	}
	return c
}

// cmpRule keeps the first rule found.
func cmpRule(first, next *Everything) *Everything {
	if first != nil {
		return first
	}
	return next
}

func (pl Planner) loadMaps(ctx context.Context, r *repo.Repo, s Settings, in *input) {
	var m *selection.Maps
	var err error
	if s.Maps != "" {
		m, err = selection.Load(s.Maps)
	} else {
		var commits []string
		if commits, err = r.FirstParents(ctx, in.base, selection.Window); err == nil {
			m, err = selection.Fetch(ctx, pl.GH(r.Root), commits)
		}
	}
	if err != nil {
		in.mapsErr = &Everything{Rule: RuleMaps, Detail: err.Error()}
		return
	}
	in.maps = m
}

// checkTags parses every suite's tag expression, so a suite that cannot
// say which scenarios it runs selects everything rather than nothing.
func checkTags(c *capabilityprofile.Catalog) error {
	for _, s := range c.Definitions() {
		if s.GherkinTagExpression == "" {
			continue
		}
		if _, err := tagexpressions.Parse(s.GherkinTagExpression); err != nil {
			return fmt.Errorf("%w: suite %s tags %q: %w", errFeatures, s.ID(), s.GherkinTagExpression, err)
		}
	}
	return nil
}
