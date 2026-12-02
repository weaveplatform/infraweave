package plan

import (
	"context"
	"errors"
	"fmt"

	tagexpressions "github.com/cucumber/tag-expressions/go/v6"
	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan/graph"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/plan/maps"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/plan/repo"
	"github.com/weaveplatform/infraweave/test/lab/suite"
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
}

// Planner runs the commands a plan reads: git, go and gh. The suite
// catalog is the embedded one unless Catalog replaces it.
type Planner struct {
	Git     repo.Git
	Go      graph.Runner
	GH      func(dir string) selection.GH
	Catalog func() (*suite.Catalog, error)
	// Dir is a directory in the repository; empty is the working directory.
	Dir string
}

// Default runs git, go and gh from PATH against the embedded suite files.
func Default() Planner {
	return Planner{Git: repo.Command, Go: graph.Go, GH: selection.Command, Catalog: suite.Load, Dir: "."}
}

// NewCommand returns the plan command; load reads its settings.
func NewCommand(load func(*cobra.Command) (Settings, error), pl Planner) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Print the tests, features, suites and images a change selects",
		Long: "plan diffs the working tree, or --head, against the merge-base of HEAD and " + Mainline + ",\n" +
			"or --base, and prints the unit and acc packages, acceptance features, runner-local\n" +
			"suites and images the change selects, each with its reasons, or everything with\n" +
			"the rule that forced it. --explain prints the chain of reasons for one package,\n" +
			"feature, suite, image or changed path instead.",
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
	setting("base", "", "revision to diff from (default: the merge-base of HEAD and "+Mainline+")")
	setting("head", "", "commit to plan, which must be checked out (default: the working tree)")
	setting("maps", "", "directory holding reads.json and features.json (default: fetch selection-maps-<commit>)")
	setting("format", FormatJSON, "output format: json or text")
	cmd.Flags().String("explain", "", "print the chain of reasons for a package, feature, suite, image or path")
	return cmd
}

// Plan plans the change s names. Only a directory outside a repository
// or unreadable suite files fail it: whatever else the plan cannot
// establish selects everything.
func (pl Planner) Plan(ctx context.Context, s Settings) (*Plan, error) {
	catalog, err := pl.Catalog()
	if err != nil {
		return nil, fmt.Errorf("suite files: %w", err)
	}
	r, err := repo.Open(ctx, pl.Git, pl.Dir)
	if err != nil {
		return nil, fmt.Errorf("plan: %w", err)
	}
	in := input{catalog: catalog, head: "worktree"}
	head := pl.revisions(ctx, r, s, &in)
	if in.revision == nil {
		changed, err := r.Changed(ctx, in.base, head)
		if err != nil {
			in.revision = &Everything{Rule: RuleBase, Detail: err.Error()}
		} else {
			in.changed, in.rootChanged = changed.Paths, changed.Root
		}
	}
	if g, err := graph.Load(ctx, pl.Go, r.Root); err != nil {
		in.goList = &Everything{Rule: RuleGoList, Detail: err.Error()}
	} else {
		in.graph = g
	}
	if fs, err := readFeatures(r.Root, catalog.Partitions()); err != nil {
		in.featErr = &Everything{Rule: RuleFeatures, Detail: err.Error()}
	} else if err := checkTags(catalog); err != nil {
		in.featErr = &Everything{Rule: RuleFeatures, Detail: err.Error()}
	} else {
		in.features = fs
	}
	if in.revision == nil && pathRule(in.changed) == nil && in.goList == nil && in.featErr == nil {
		pl.loadMaps(ctx, r, s, &in)
	}
	p := choose(in)
	if in.graph != nil {
		p.module = in.graph.Module
	}
	return p, nil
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
func checkTags(c *suite.Catalog) error {
	for _, s := range c.Suites() {
		if s.Tags == "" {
			continue
		}
		if _, err := tagexpressions.Parse(s.Tags); err != nil {
			return fmt.Errorf("%w: suite %s tags %q: %w", errFeatures, s.Name, s.Tags, err)
		}
	}
	return nil
}
