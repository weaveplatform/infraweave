package plan

import (
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"strconv"
	"strings"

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
			"or --base, and prints what the change selects, each entry with its reasons: the\n" +
			"unit packages, the native acc packages, the acceptance features by partition, the\n" +
			"runner-local suites and the images. It reads the selection maps of the base, or\n" +
			"of the newest of its first parents that has them, to learn which packages each\n" +
			"feature covers and which files each package's tests read.\n\n" +
			"A change it cannot attribute selects everything rather than nothing, naming the\n" +
			"rule: base or head that does not resolve, a path that forces everything (go.mod,\n" +
			"the Makefile, the workflows, the suite files, the selector itself), a go list\n" +
			"failure, a feature it cannot place, or maps it cannot load. None of these is an\n" +
			"error: plan fails only outside a repository or when the suite files do not load.\n\n" +
			"plan runs git and go list, and gh to fetch the maps unless --maps names them. It\n" +
			"writes nothing and provisions nothing. --explain prints the chain of reasons for\n" +
			"one package, feature, suite, image or changed path instead of the plan.",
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
		"Values: json prints the plan, schema 1, for CI to fan out from; text prints the\n"+
		"same entries and reasons for a reader.\n"+
		"When: text at a terminal, json in CI.")
	cmd.Flags().String("explain", "", "Print the chain of reasons behind one entry instead of the plan.\n"+
		"Values: a package, as an import path or a directory; a feature, relative to\n"+
		"test/acceptance or to the repository; a suite; an image; or any other path, for\n"+
		"every entry a change to it selected.\n"+
		"Default: none; the plan prints.\n"+
		"When: to learn why a change selects something. It is no setting, so no variable\n"+
		"or file key sets it.")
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
	in.fips = pl.fips(ctx, r, in)
	if s.Maps == "" && in.maps != nil && in.maps.Commit != in.base {
		older, err := r.Changed(ctx, in.maps.Commit, in.base)
		if err != nil {
			in.mapsErr = &Everything{Rule: RuleMaps, Detail: err.Error()}
		} else {
			in.changed = append(in.changed, older.Paths...)
			in.rootChanged = append(in.rootChanged, older.Root...)
		}
	}
	p := choose(in)
	if in.graph != nil {
		p.module = in.graph.Module
	}
	return p, nil
}

func (pl Planner) fips(ctx context.Context, r *repo.Repo, in input) FIPSSelection {
	if in.revision != nil || in.graph == nil {
		return FIPSSelection{Selected: true, Reason: "the changed packages could not be determined"}
	}
	for _, file := range in.changed {
		if file == "go.mod" || file == "go.sum" || file == "Makefile" ||
			under(file, ".github/workflows") || under(file, ".github/actions") {
			return FIPSSelection{Selected: true, Reason: "changed " + file}
		}
		if pkg, ok := in.graph.Owner(file); ok && pkg.Crypto {
			return FIPSSelection{Selected: true, Reason: pkg.ImportPath + " imports Go cryptography directly"}
		}
		if strings.HasSuffix(file, ".go") && pl.importedCrypto(ctx, r.Root, in.base, file) {
			return FIPSSelection{Selected: true, Reason: "changed " + file + " which imported Go cryptography"}
		}
	}
	return FIPSSelection{Reason: "no change to Go cryptography, module metadata or build flags"}
}

func (pl Planner) importedCrypto(ctx context.Context, root, base, file string) bool {
	raw, err := pl.Git(ctx, root, "show", base+":"+file)
	if err != nil {
		return false
	}
	syntax, err := parser.ParseFile(token.NewFileSet(), file, raw, parser.ImportsOnly)
	if err != nil {
		return false
	}
	for _, imp := range syntax.Imports {
		name, err := strconv.Unquote(imp.Path.Value)
		if err == nil && graph.Cryptographic(name) {
			return true
		}
	}
	return false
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
