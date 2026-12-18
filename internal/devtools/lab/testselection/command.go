package testselection

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	tagexpressions "github.com/cucumber/tag-expressions/go/v6"
	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/graph"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/repo"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// Mainline is the revision whose merge-base with HEAD is the default base.
const Mainline = "origin/main"

// SettingKey is the flag annotation that names a flag's setting key, so
// --base binds select-tests.base, which INFRAWEAVE_LAB_SELECT_TESTS_BASE also sets. A flag
// without it is no setting.
const SettingKey = "infraweave-lab/setting"

// The output formats.
const (
	FormatJSON          = "json"
	FormatText          = "text"
	FormatGitHubOutput  = "github-output"
	FormatGitHubSummary = "github-summary"
)

// ErrFormat is returned for a --format that is not one of the output
// formats.
var ErrFormat = errors.New("format")

// ErrReadFlags is returned for --read together with a flag that selects.
var ErrReadFlags = errors.New("flags conflict")

// Settings are test selection's settings, the test selection section of infraweave-lab's
// configuration.
type Settings struct {
	// Base is the revision to diff from; empty is the merge-base of HEAD
	// and Mainline.
	Base string `mapstructure:"base"`
	// Head is the commit to sel, which must be the one checked out; empty
	// selects the working tree.
	Head string `mapstructure:"head"`
	// Maps is a directory holding reads.json; empty fetches the
	// selection-maps artifact.
	Maps string `mapstructure:"maps"`
	// Format is json, text, github-output or github-summary.
	Format string `mapstructure:"format"`
	// Read is a test selection file to render instead of selecting; empty selects.
	Read string `mapstructure:"read"`
	// HeadRef is the pull request's head branch, which says whether
	// release-please opened it; empty is GITHUB_HEAD_REF.
	HeadRef string `mapstructure:"head-ref"`
}

// headRefVariable is the variable GitHub Actions sets to a pull request's
// head branch.
const headRefVariable = "GITHUB_HEAD_REF"

// Selector runs the commands a test selection reads: git, go and gh. The capability
// profile catalog is the embedded one unless Catalog replaces it.
type Selector struct {
	Git     repo.Git
	Go      graph.Runner
	GH      func(dir string) selection.GH
	Catalog func() (*capabilityprofile.Catalog, error)
	// Dir is a directory in the repository; empty is the working directory.
	Dir string
}

// Default runs git, go and gh from PATH against the embedded capability
// profile files.
func Default() Selector {
	return Selector{Git: repo.Command, Go: graph.Go, GH: selection.Command, Catalog: capabilityprofile.Load, Dir: "."}
}

// NewCommand returns the test selection command; load reads its settings.
func NewCommand(load func(*cobra.Command) (Settings, error), pl Selector) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "select-tests",
		Short: "Print the parallel job partitions, capability profiles, images, FIPS shards, Go jobs and checks a change selects",
		Long: "select-tests diffs the working tree, or --head, against the merge-base of HEAD and " + Mainline + ",\n" +
			"or --base, and prints what the change selects, each entry with its reasons: the\n" +
			"pull-request parallel job partitions of the product gherkin feature scenarios,\n" +
			"each of which runs whole, the runner-local capability profiles, the images\n" +
			"(server, worker and each runner image, each when one of its own inputs changed,\n" +
			"with the runner image matrix), whether the FIPS shards run, which a change to a\n" +
			"package that imports crypto selects, and which Go jobs run: tests\n" +
			"(unit and native), build (cross-compile and govulncheck) and lint, each when one\n" +
			"of its inputs changed, and which checks run: the workflow lint, which a change\n" +
			"under .github/workflows or .github/actions selects, and the reference and\n" +
			"generated checks (make verify-reference and make verify-generate), which a change\n" +
			"to a file they read or write, or to a package their tools link, selects. Which\n" +
			"packages the tests run again is not in the sel: Go's test cache restored from\n" +
			"main decides that. A changed feature file selects the parallel job partitions\n" +
			"that place its gherkin feature scenarios; a change that the features' test\n" +
			"binary or a binary under cmd links, or that the features' test binary read,\n" +
			"selects every one. A changed capability profile file selects the capability\n" +
			"profile it defines, and the placement file every parallel job partition. It\n" +
			"reads the read map, reads.json, of the base, or of the newest of its first\n" +
			"parents that has it, to learn which files each package's tests read.\n\n" +
			"A change it cannot attribute selects everything rather than nothing, naming the\n" +
			"rule: base or head that does not resolve, a path that forces everything (go.mod,\n" +
			"go.sum, the Makefile, .testcoverage.yml, the selector itself, the workflow with\n" +
			"the job named Quality gate and the local actions and workflows it uses),\n" +
			"a go list failure, a feature it cannot place, or a read map it cannot load. None\n" +
			"of these is an error: test selection fails only outside a repository or when the\n" +
			"capability profile files do not load.\n\n" +
			"select-tests runs git and go list, and gh to fetch the read map unless --maps names it.\n" +
			"It writes nothing and provisions nothing. --explain prints the chain of reasons\n" +
			"for one parallel job partition, capability profile, image, the FIPS shards, a Go\n" +
			"job, a check or a changed path instead of the test selection.",
		Example: "  # The test selection for the working tree against origin/main, for a reader\n" +
			"  infraweave-lab select-tests --format text\n\n" +
			"  # Why does this change select the core parallel job partition?\n" +
			"  infraweave-lab select-tests --explain core\n\n" +
			"  # What did a change to this feature file select?\n" +
			"  infraweave-lab select-tests --explain test/acceptance/features/stacks/destroy.feature\n\n" +
			"  # CI: a pull request's head against its merge-base, with the read map already downloaded\n" +
			"  infraweave-lab select-tests --head \"$GITHUB_SHA\" --maps selection-maps > test-selection.json",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if !slices.Contains(formats, s.Format) {
				return fmt.Errorf("%w %q is not one of %s", ErrFormat, s.Format, strings.Join(formats, ", "))
			}
			if s.HeadRef == "" {
				s.HeadRef = os.Getenv(headRefVariable)
			}
			explain, _ := cmd.Flags().GetString("explain")
			p, err := pl.selectionOrRead(cmd.Context(), s, explain)
			if err != nil {
				return err
			}
			if explain != "" {
				return p.Explain(cmd.OutOrStdout(), explain)
			}
			switch s.Format {
			case FormatText:
				return p.WriteText(cmd.OutOrStdout())
			case FormatGitHubOutput, FormatGitHubSummary:
				return pl.writeGitHub(cmd.OutOrStdout(), s.Format, p)
			}
			return p.WriteJSON(cmd.OutOrStdout())
		},
	}
	setting := func(name, value, usage string) {
		cmd.Flags().String(name, value, usage)
		_ = cmd.Flags().SetAnnotation(name, SettingKey, []string{"select-tests." + name})
	}
	setting("base", "", "Revision to diff from.\n"+
		"Values: any revision git resolves: a commit, a branch or a tag. One that does not\n"+
		"resolve selects everything, with rule base.\n"+
		"Default: the merge-base of HEAD and "+Mainline+".\n"+
		"When: to select tests against something other than main, such as a stacked branch's\n"+
		"parent.")
	setting("head", "", "Commit to select tests for. go list reads the checked-out packages, so it must be HEAD.\n"+
		"Values: a revision that resolves to the checked-out commit; any other selects\n"+
		"everything, with rule head.\n"+
		"Default: the working tree, uncommitted changes included.\n"+
		"When: in CI, so the test selection names the commit it selected rather than worktree.")
	setting("maps", "", "Directory holding the read map, reads.json.\n"+
		"Values: a directory. A read map that does not load selects everything, with rule\n"+
		"maps. Any other file in the directory is not read.\n"+
		"Default: none; test selection fetches the selection-maps-<commit> artifact with gh for the\n"+
		"base, or the newest of its first parents that has one.\n"+
		"When: offline, in CI after downloading the artifact, or to try a read map you\n"+
		"recorded.")
	setting("format", FormatJSON, "Output format.\n"+
		"Values: json prints the sel, schema "+strconv.Itoa(Schema)+", for CI to fan out from; text prints the\n"+
		"same entries and reasons for a reader; github-output prints one name=value line\n"+
		"per output the gate workflow's jobs read, for a GITHUB_OUTPUT file; github-summary\n"+
		"prints the test selection's table for a GITHUB_STEP_SUMMARY file.\n"+
		"When: text at a terminal, json in CI, the github formats in the workflow's test selection\n"+
		"job.")
	setting("read", "", "Test selection file to render instead of selecting.\n"+
		"Values: the JSON file infraweave-lab select-tests printed, of schema "+strconv.Itoa(Schema)+". It cannot be combined\n"+
		"with --base, --head, --maps or --explain, which select tests.\n"+
		"Default: none; test selection selects the change.\n"+
		"When: to render a stored test selection in another format, as CI does to write the\n"+
		"outputs and the summary of the test selection it just made.")
	setting("head-ref", "", "Head branch of the pull request selected, which marks release-please's.\n"+
		"Values: a branch name; one that starts "+releaseBranchPrefix+" sets the test selection's\n"+
		"releasePullRequest and the output release-pull-request. It selects nothing.\n"+
		"Default: $"+headRefVariable+", which GitHub Actions sets on a pull request.\n"+
		"When: to select tests for a release-please pull request outside its run.")
	cmd.Flags().String("explain", "", "Print the chain of reasons behind one entry instead of the test selection.\n"+
		"Values: a parallel job partition, such as core; a capability profile; an image;\n"+
		"fips, for the FIPS shards; a Go job: tests, build or lint; a check:\n"+
		"check:workflows, check:reference or check:generated; or any other path, such as\n"+
		"a feature file, for every entry a change to it selected.\n"+
		"Default: none; the test selection prints.\n"+
		"When: to learn why a change selects something. It is no setting, so no variable\n"+
		"or file key sets it.")
	return cmd
}

// formats are the --format values.
var formats = []string{FormatJSON, FormatText, FormatGitHubOutput, FormatGitHubSummary}

// selectionOrRead returns the test selection s.Read stores, or selects the change s names.
// Reading a test selection takes no selecting input, so one given with it is a
// mistake rather than something to ignore. The head ref is left out: it
// defaults to a variable GitHub Actions sets in every step of a pull
// request's run, the one that reads the stored test selection included.
func (pl Selector) selectionOrRead(ctx context.Context, s Settings, explain string) (*Selection, error) {
	if s.Read == "" {
		return pl.Selection(ctx, s)
	}
	for _, f := range []struct{ name, value string }{{"base", s.Base}, {"head", s.Head}, {"maps", s.Maps}, {"explain", explain}} {
		if f.value != "" {
			return nil, fmt.Errorf("%w: --read and --%s", ErrReadFlags, f.name)
		}
	}
	return Read(s.Read)
}

// writeGitHub writes the test selection in a GitHub format, which names the catalogue's
// parallel job partitions in its matrices.
func (pl Selector) writeGitHub(w io.Writer, format string, p *Selection) error {
	catalog, err := pl.Catalog()
	if err != nil {
		return fmt.Errorf("capability profile files: %w", err)
	}
	outs, err := p.Outputs(catalog)
	if err != nil {
		return err
	}
	if format == FormatGitHubOutput {
		return WriteGitHubOutput(w, outs)
	}
	return WriteGitHubSummary(w, p, outs)
}

// Selection selects the change s names. Only a directory outside a repository,
// unreadable capability profile files, a bake file whose targets cannot be listed, and
// a versions.json that does not read when a runner image is selected fail
// it: the images and the runner image matrix are named by those files, so
// there is nothing to select instead. Whatever else the test selection cannot
// establish selects everything.
func (pl Selector) Selection(ctx context.Context, s Settings) (*Selection, error) {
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
	gate(ctx, r, &in)
	if in.revision == nil && pathRule(in.changed, in.gate) == nil && in.gateErr == nil && in.goList == nil && in.featErr == nil {
		pl.loadMaps(ctx, r, s, &in)
		if s.Maps == "" && unrecordedBase(ctx, r, head, &in) {
			gate(ctx, r, &in)
		}
	}
	if in.revision == nil {
		in.versions = versionsCauses(ctx, r, &in)
	}
	in.class, in.releasePullRequest = classOf(in.changed), isReleasePullRequest(s.HeadRef)
	return choose(in)
}

// load reads what a test selection starts from: the capability profile catalogue,
// the repository, the bake file's targets, the resolved revisions, the
// import graph and the features. What it cannot establish is left in the
// input as the rule that selects everything; only unreadable capability
// profile files, a directory outside a repository and a bake file it cannot list fail it.
// It returns the repository and the head commit to diff, or "" for the
// working tree.
func (pl Selector) load(ctx context.Context, s Settings) (input, *repo.Repo, string, error) {
	catalog, err := pl.Catalog()
	if err != nil {
		return input{}, nil, "", fmt.Errorf("capability profile files: %w", err)
	}
	r, err := repo.Open(ctx, pl.Git, pl.Dir)
	if err != nil {
		return input{}, nil, "", fmt.Errorf("select-tests: %w", err)
	}
	targets, err := image.Targets(r.Root)
	if err != nil {
		return input{}, nil, "", fmt.Errorf("select-tests: %w", err)
	}
	in := input{catalog: catalog, head: "worktree", root: r.Root, targets: targets}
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

// unrecordedBase diffs from the commit of fetched maps older than the
// base. The maps and the coverage baseline describe the tree of the
// commit that recorded them: a published record of main, or the landed
// pull request's run that tested the same tree. Maps older than the base
// mean no run recorded the base's tree, as for a pull request merged
// behind main or with a red run, or a direct push, so a diff from the base
// would miss what landed since the maps: a test whose reads it changed
// keeps a stale entry, and the baseline lacks the code it added. Diffing
// from the maps' commit selects that as the test selection's own, and the test selection names
// the base it could not use. It reports whether the diff moved.
func unrecordedBase(ctx context.Context, r *repo.Repo, head string, in *input) bool {
	if in.maps == nil || in.maps.Commit == in.base {
		return false
	}
	changed, err := r.Changed(ctx, in.maps.Commit, head)
	if err != nil {
		in.revision = &Everything{Rule: RuleBase, Detail: err.Error()}
		return false
	}
	in.unrecorded = in.base
	in.base, in.changed, in.rootChanged = in.maps.Commit, changed.Paths, changed.Root
	return true
}

// gate sets in.gate to the changed paths that are the gate workflow or
// that it uses, reading each workflow and action from the working tree,
// which holds the head, or from the base when the change deleted it. A
// file it cannot read sets in.gateErr, which selects everything: an
// unreadable workflow may be the gate.
func gate(ctx context.Context, r *repo.Repo, in *input) {
	in.gate, in.gateErr = nil, nil
	if in.revision != nil || !slices.ContainsFunc(in.changed, isGitHubConfiguration) {
		return
	}
	read := func(p string) ([]byte, error) {
		raw, err := os.ReadFile(filepath.Join(r.Root, filepath.FromSlash(p)))
		if errors.Is(err, fs.ErrNotExist) {
			return r.Show(ctx, in.base, p)
		}
		return raw, err //nolint:wrapcheck // gateFiles names the file it read
	}
	entries, err := os.ReadDir(filepath.Join(r.Root, filepath.FromSlash(workflowsDir)))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		in.gateErr = &Everything{Rule: RulePath, Detail: "list the workflows: " + err.Error()}
		return
	}
	var workflows []string
	for _, e := range entries {
		if p := path.Join(workflowsDir, e.Name()); !e.IsDir() && isWorkflow(p) {
			workflows = append(workflows, p)
		}
	}
	files, err := gateFiles(read, workflows, in.changed)
	if err != nil {
		in.gateErr = &Everything{Rule: RulePath, Detail: err.Error()}
		return
	}
	in.gate = files
}

// revisions resolves the base and head into in, setting the base or head
// rule when one does not resolve, and returns the head commit to diff, or
// "" for the working tree.
func (pl Selector) revisions(ctx context.Context, r *repo.Repo, s Settings, in *input) string {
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

func (pl Selector) loadMaps(ctx context.Context, r *repo.Repo, s Settings, in *input) {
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

// checkTags parses every capability profile's tag expression, so one that
// cannot say which gherkin feature scenarios it runs selects everything
// rather than nothing.
func checkTags(c *capabilityprofile.Catalog) error {
	for _, s := range c.Definitions() {
		if s.GherkinTagExpression == "" {
			continue
		}
		if _, err := tagexpressions.Parse(s.GherkinTagExpression); err != nil {
			return fmt.Errorf("%w: capability profile %s tags %q: %w", errFeatures, s.ID(), s.GherkinTagExpression, err)
		}
	}
	return nil
}
