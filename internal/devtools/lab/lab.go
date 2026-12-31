package lab

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/app"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/baseline"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/bootstrap"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/changed"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/chat"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/chat/workbench"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/drift"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/fipsgate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/gocache"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/identifiers"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/issue"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/misses"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/mtimes"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/password"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/publications"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/readmap"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/reap/githubsources"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/releasecheck"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/revision"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/status"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/graph"
	selection "github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/maps"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection/repo"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
	"github.com/weaveplatform/infraweave/internal/platform/buildinfo"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/githubapp"
)

// EnvPrefix prefixes every setting's environment variable:
// INFRAWEAVE_LAB_FIPS sets fips.
const EnvPrefix = "INFRAWEAVE_LAB"

// Config is every setting, from flag > INFRAWEAVE_LAB_* environment >
// --config file. A file key that names no setting is refused.
type Config struct {
	// FIPS selects the certified FIPS form of what a command prints or runs.
	FIPS bool `mapstructure:"fips"`
	// Selection holds select-tests's settings: INFRAWEAVE_LAB_SELECT_TESTS_BASE sets select-tests.base.
	Selection testselection.Settings `mapstructure:"select-tests"`
	// Matrix holds matrix's settings: INFRAWEAVE_LAB_MATRIX_TEST_SELECTION sets
	// matrix.test-selection.
	Matrix MatrixSettings `mapstructure:"matrix"`
	// Run holds the settings of run, up, down and verify:
	// INFRAWEAVE_LAB_RUN_TAGS sets run.tags, INFRAWEAVE_LAB_RUN_ROOT
	// run.root.
	Run RunSettings `mapstructure:"run"`
	// Tunnel holds the tunnel commands' settings:
	// INFRAWEAVE_LAB_TUNNEL_SESSION_DIRECTORY sets tunnel.session-directory.
	Tunnel tunnel.Settings `mapstructure:"tunnel"`
	// App holds the app commands' settings; the App's credentials are no
	// setting and come from the environment alone.
	App app.Settings `mapstructure:"app"`
	// TLS holds the tls commands' settings.
	TLS pki.Settings `mapstructure:"tls"`
	// Password holds the password commands' settings.
	Password password.Settings `mapstructure:"password"`
	// Maps holds the maps commands' settings.
	Maps readmap.Settings `mapstructure:"maps"`
	// Misses holds the misses command's settings.
	Misses misses.Settings `mapstructure:"misses"`
	// Bootstrap holds bootstrap's settings: INFRAWEAVE_LAB_BOOTSTRAP_REPO
	// sets bootstrap.repo.
	Bootstrap bootstrap.Settings `mapstructure:"bootstrap"`
	// Unit holds unit's settings: INFRAWEAVE_LAB_UNIT_PACKAGES sets
	// unit.packages.
	Unit UnitSettings `mapstructure:"unit"`
	// FIPSGate holds the fips-gate commands' settings:
	// INFRAWEAVE_LAB_FIPS_GATE_DIRECTORY sets fips-gate.directory.
	FIPSGate fipsgate.Settings `mapstructure:"fips-gate"`
	// Revision holds the revision commands' settings:
	// INFRAWEAVE_LAB_REVISION_DIRECTORY sets revision.directory.
	Revision revision.Settings `mapstructure:"revision"`
	// Changed holds changed's settings: INFRAWEAVE_LAB_CHANGED_JOB sets
	// changed.job.
	Changed changed.Settings `mapstructure:"changed"`
	// Baseline holds the baseline commands' settings:
	// INFRAWEAVE_LAB_BASELINE_COMMIT sets baseline.commit.
	Baseline baseline.Settings `mapstructure:"baseline"`
	// GoCache holds the gocache commands' settings:
	// INFRAWEAVE_LAB_GOCACHE_SINCE sets gocache.since.
	GoCache gocache.Settings `mapstructure:"gocache"`
	// Identifiers holds the identifiers commands' settings:
	// INFRAWEAVE_LAB_IDENTIFIERS_FILE sets identifiers.file.
	Identifiers identifiers.Settings `mapstructure:"identifiers"`
	// Issue holds issue's settings: INFRAWEAVE_LAB_ISSUE_TITLE sets
	// issue.title.
	Issue issue.Settings `mapstructure:"issue"`
	// Status holds status's settings: INFRAWEAVE_LAB_STATUS_COMMIT sets
	// status.commit.
	Status status.Settings `mapstructure:"status"`
	// ReleaseCheck holds release-check's settings:
	// INFRAWEAVE_LAB_RELEASE_CHECK_BASE sets release-check.base.
	ReleaseCheck releasecheck.Settings `mapstructure:"release-check"`
	// Reap holds reap's settings: INFRAWEAVE_LAB_REAP_BOUND sets
	// reap.bound.
	Reap reap.Settings `mapstructure:"reap"`
	// Publications holds the publications commands' settings:
	// INFRAWEAVE_LAB_PUBLICATIONS_COMMIT sets publications.commit.
	Publications publications.Settings `mapstructure:"publications"`
	// Chat holds chat's settings: INFRAWEAVE_LAB_CHAT_SERVICE sets
	// chat.service. The service's credentials are no setting.
	Chat chat.Settings `mapstructure:"chat"`
}

// sections are the commands whose flags are settings of the section of
// the command's name: tunnel url's --session-directory is
// tunnel.session-directory.
var sections = []string{
	"tunnel",
	"app",
	"tls",
	"password",
	"maps",
	"misses",
	"bootstrap",
	"fips-gate",
	"revision",
	"changed",
	"baseline",
	"gocache",
	"identifiers",
	"issue",
	"status",
	"release-check",
	"reap",
	"publications",
	"chat",
}

// Execute runs infraweave-lab with the process's arguments, cancelling the
// command's context on an interrupt or SIGTERM, and returns its exit code.
func Execute() int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return Run(ctx, os.Args[1:], os.Stdout, os.Stderr)
}

// Run runs infraweave-lab with args, writing to stdout and stderr, and
// returns its exit code: 0, or 1 after printing the error.
func Run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	return execute(ctx, NewRoot(), args, stdout, stderr) //nolint:contextcheck // RunE takes ctx from cmd.Context(), which ExecuteContext sets
}

// execute runs root with args and returns the exit code Run documents.
func execute(ctx context.Context, root *cobra.Command, args []string, stdout, stderr io.Writer) int {
	root.SetArgs(args)
	root.SetOut(stdout)
	root.SetErr(stderr)
	if err := root.ExecuteContext(ctx); err != nil {
		_, _ = fmt.Fprintln(stderr, "infraweave-lab:", err)
		return 1
	}
	return 0
}

// NewRoot returns the infraweave-lab command tree.
func NewRoot() *cobra.Command { return newRoot(defaultTools()) }

func newRoot(t tools) *cobra.Command {
	root := &cobra.Command{
		Use:   "infraweave-lab",
		Short: "Selection, run and provision the capability profiles and prepare their fixtures",
		Long: "infraweave-lab is the entry point to the acceptance runs, locally and in CI. It\n" +
			"reads the capability profile files of test/lab/hosting-environments, the\n" +
			"definitions the acceptance harness places gherkin feature scenarios by, and:\n\n" +
			"  - lists the capability profiles and prints the CI matrix built from them\n" +
			"    (capability-profile, matrix);\n" +
			"  - prints what a change selects, and why (select-tests);\n" +
			"  - runs the unit tests one package at a time on Go's test cache (unit);\n" +
			"  - runs a capability profile on its platform (run), or provisions, checks and removes a\n" +
			"    platform's deployment on its own (up, verify, down), and prints a running\n" +
			"    capability profile's progress (progress);\n" +
			"  - checks everything a cloud run needs before a reviewer approves it, and\n" +
			"    writes the review (preflight);\n" +
			"  - prepares the hosted VCS providers' fixtures: their tunnel, their GitHub App,\n" +
			"    their TLS fixture and their password hashes (tunnel, app, tls, password);\n" +
			"  - pushes the fixed history to each repository the hosted-vcs-providers roots\n" +
			"    create (seed-repository);\n" +
			"  - writes the Teams app package the live chat runs post with (teams-app-package);\n" +
			"  - applies the one-time cloud roots and writes the GitHub environment secrets\n" +
			"    their outputs feed (bootstrap);\n" +
			"  - sets each tracked file's modification time to a time derived from its\n" +
			"    content, so Go's test cache hits in every checkout (mtimes);\n" +
			"  - records each certified FIPS shard's execution and requires every selected\n" +
			"    shard to pass (fips-gate);\n" +
			"  - records the revision a job tested, for its validation- artifact (revision);\n" +
			"  - decides whether a scheduled job has something to run, because something it\n" +
			"    covers changed since its last pass (changed);\n" +
			"  - merges a run's coverage with main's coverage baseline, and checks, fetches\n" +
			"    and publishes the baseline (baseline);\n" +
			"  - packs what a job used of Go's build and test cache, for main to publish\n" +
			"    (gocache);\n" +
			"  - masks a cloud job's account identifiers in its log and searches what it is\n" +
			"    about to upload for them (identifiers);\n" +
			"  - checks that every cloud capability profile passed on a release's base commit\n" +
			"    (release-check);\n" +
			"  - chooses the published worker artifacts and server image a cloud run\n" +
			"    installs, refusing an older publication whose inputs changed since\n" +
			"    (publications);\n" +
			"  - checks the Slack or Microsoft Teams integration against the real service with\n" +
			"    a person at the terminal, never in CI (chat).\n\n" +
			"Every setting is a flag, an INFRAWEAVE_LAB_* environment variable or a key of the\n" +
			"--config YAML file, in that order of precedence. Every command exits 0 when it\n" +
			"succeeds and 1, printing \"infraweave-lab: <error>\" to standard error, when it\n" +
			"fails.\n\n" +
			"The model, every setting and when to use each command are in\n" +
			"docs/testing/infraweave-lab.md.",
		Example: "  # What does my change select, and why?\n" +
			"  infraweave-lab select-tests --format text\n\n" +
			"  # Run the core parallel job partition; make accept PARALLEL_JOB_PARTITION=core does the same\n" +
			"  infraweave-lab run --hosting-environment local-machine --capability-profile product-feature-acceptance \\\n" +
			"    --parallel-job-partition core\n\n" +
			"  # Provision the Docker services, check them and remove them\n" +
			"  infraweave-lab up --hosting-environment local-machine --capability-profile policy-workflows \\\n" +
			"    --directory /tmp/infraweave-lab-policies\n" +
			"  infraweave-lab verify --directory /tmp/infraweave-lab-policies\n" +
			"  infraweave-lab down --directory /tmp/infraweave-lab-policies",
		Version:       buildinfo.Version(),
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE:          func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	root.PersistentFlags().String("config", "", "YAML file of settings: fips at the top, and the sections sel, matrix, unit,\n"+
		"run, tunnel, app, tls, password, maps, misses, bootstrap, fips-gate, revision,\n"+
		"changed, baseline, gocache, identifiers, issue, status, release-check, reap, publications\n"+
		"and chat, whose keys are their commands' flag names;\n"+
		"run, up, down, verify and preflight read run, and the repeated --capability-profile\n"+
		"of preflight and run is run.capability-profiles.\n"+
		"Values: the path of a YAML file. A key that names no setting fails the command.\n"+
		"Default: none; the settings come from flags and INFRAWEAVE_LAB_* variables alone.\n"+
		"When: to keep settings across commands, such as run.root and run.terraform for\n"+
		"up, verify and down; a flag or variable overrides the file.")
	root.AddCommand(newCapabilityProfile(), newMatrix(), testselection.NewCommand(func(cmd *cobra.Command) (testselection.Settings, error) {
		c, err := load(cmd)
		if err != nil {
			return testselection.Settings{}, err
		}
		return c.Selection, nil
	}, testselection.Default()),
		newUnit(t), newRun(t), newUp(t), newDown(t), newVerify(t), newControls(t), newProgress(), newPreflight(t),
		tunnel.NewCommand(section(func(c *Config) tunnel.Settings { return c.Tunnel }), tunnel.Pinned),
		app.NewCommand(section(func(c *Config) app.Settings { return c.App }), os.Getenv, githubapp.NewAppHooks),
		pki.NewCommand(section(func(c *Config) pki.Settings { return c.TLS })),
		password.NewCommand(section(func(c *Config) password.Settings { return c.Password })),
		newSeedRepository(t), newTeamsAppPackage(),
		newMaps(),
		misses.NewCommand(section(func(c *Config) misses.Settings { return c.Misses })),
		bootstrap.NewCommand(section(func(c *Config) bootstrap.Settings { return c.Bootstrap }),
			bootstrap.DefaultTools(func() (string, error) { return repositoryRoot(t.dir) })),
		newFIPSGate(t), newRevision(t), newMtimes(t), newChanged(t), newBaseline(t),
		gocache.NewCommand(section(func(c *Config) gocache.Settings { return c.GoCache }), gocache.Tools{Now: time.Now, Sleep: gocache.Sleep, Getenv: os.Getenv}),
		identifiers.NewCommand(section(func(c *Config) identifiers.Settings { return c.Identifiers }), os.Getenv),
		issue.NewCommand(section(func(c *Config) issue.Settings { return c.Issue }),
			issue.Tools{Commands: t.commands, GH: "gh", Getenv: os.Getenv}),
		status.NewCommand(section(func(c *Config) status.Settings { return c.Status }),
			status.Tools{Commands: t.commands, GH: "gh", Getenv: os.Getenv}),
		newReleaseCheck(t),
		newReap(t), newPublications(t), newChat(t),
	)
	return root
}

// newPublications returns publications, which reads the runs from the
// environment's GitHub API and diffs the repository holding the working
// directory with the test selection's image rule.
func newPublications(t tools) *cobra.Command {
	pl := testselection.Default()
	if t.dir != "" {
		pl.Dir = t.dir
	}
	return publications.NewCommand(section(func(c *Config) publications.Settings { return c.Publications }), publications.Tools{
		Getenv:  os.Getenv,
		Rebuilt: pl.Rebuilt,
	})
}

// newReleaseCheck returns release-check, which runs git and gh in the
// repository holding the working directory, each within gitBound.
func newReleaseCheck(t tools) *cobra.Command {
	root := func() (string, error) { return repositoryRoot(t.dir) }
	return releasecheck.NewCommand(section(func(c *Config) releasecheck.Settings { return c.ReleaseCheck }), releasecheck.Tools{
		Git: t.gitIn(root),
		GH: func(ctx context.Context, args ...string) ([]byte, error) {
			dir, err := root()
			if err != nil {
				return nil, err
			}
			var out bytes.Buffer
			err = command.Run(ctx, t.commands, command.Spec{Path: "gh", Args: args, Dir: dir, Env: t.environ(), Stdout: &out, Bound: gitBound})
			return out.Bytes(), err //nolint:wrapcheck // command names the query
		},
		Getenv: t.getenv,
	})
}

// newChat returns chat, which builds infraweave from the repository holding the
// working directory and asks whoever is at the terminal.
func newChat(t tools) *cobra.Command {
	return chat.NewCommand(section(func(c *Config) chat.Settings { return c.Chat }), chat.Tools{
		Commands: t.commands, Environ: t.environ, Getenv: os.Getenv, Now: time.Now, Quick: workbench.Quick, Own: workbench.Own,
		Operator: func() (chat.Operator, error) { return chat.Terminal(os.Stdin, os.Stdout) },
		Checkout: func(ctx context.Context) (string, string, error) {
			root, err := repositoryRoot(t.dir)
			if err != nil {
				return "", "", err
			}
			commit, changed, err := t.revision(ctx, root)
			if changed {
				commit += ", with local changes"
			}
			return root, commit, err
		},
	})
}

// newReap returns reap, which reads the clouds through the registered
// providers, opens the run-state store with t's environment and finds the
// repository holding the working directory.
func newReap(t tools) *cobra.Command {
	providers := &provider.Registry{}
	if t.cloudProviders != nil {
		providers = t.cloudProviders()
	}
	environ := t.environ
	if environ == nil {
		environ = os.Environ
	}
	// A reaper that cannot see the organization must fail, so a missing
	// variable fails the command before it reads any cloud, and no flag
	// switches the sweeper off.
	sources, sourcesErr := githubsources.New(os.Getenv, "")
	var sweepers []reap.Sweeper
	if sourcesErr == nil {
		sweepers = []reap.Sweeper{sources}
	}
	// A hosted VCS provider whose variables are unset is skipped, so the
	// reaper reads every registered provider and needs no flag. A host
	// without a client reaches the APIs through Call's bounded one.
	stale := vcsProviders().StaleSweeps(hostedvcsproviders.Host{Getenv: os.Getenv})
	vcsSweeps := make([]reap.VCSSweep, 0, len(stale))
	for _, s := range stale {
		vcsSweeps = append(vcsSweeps, s)
	}
	cmd := reap.NewCommand(section(func(c *Config) reap.Settings { return c.Reap }), reap.Tools{
		Providers: providers, Commands: t.commands, GH: "gh", Git: t.git, Getenv: os.Getenv, Now: time.Now, Sweepers: sweepers, VCSSweeps: vcsSweeps,
		Open: func(ctx context.Context, s reap.Settings) (runstate.Store, error) {
			return runstate.Open(ctx, s.RunState, s.RunStateRole, s.RunStateRegion, environ()) //nolint:wrapcheck // reap names the store
		},
		Root: func() (string, error) { return repositoryRoot(t.dir) },
	})
	if sourcesErr != nil {
		cmd.PreRunE = func(*cobra.Command, []string) error { return fmt.Errorf("reap: %w", sourcesErr) }
	}
	return cmd
}

// baselineTree is what a merged baseline keeps of a checkout: its
// capability profiles' IDs and the IDs of the parallel job partitions of
// each capability profile placed in them.
func baselineTree(string) (baseline.Tree, error) {
	c, err := capabilityprofile.Load()
	if err != nil {
		return baseline.Tree{}, err //nolint:wrapcheck // capabilityprofile names the failure
	}
	var tree baseline.Tree
	for _, s := range c.Definitions() {
		tree.CapabilityProfiles = append(tree.CapabilityProfiles, s.ID())
		if s.RunTriggerCadence != capabilityprofile.CadencePullRequest {
			tree.MainOnly = append(tree.MainOnly, s.ID())
		}
		if s.GherkinPlacement != capabilityprofile.PlacementParallelJobPartitions {
			continue
		}
		for _, p := range c.Placement().ParallelJobPartitions {
			tree.ParallelJobPartitions = append(tree.ParallelJobPartitions, s.ID()+"/"+p.Name)
		}
	}
	return tree, nil
}

// newBaseline returns baseline, which runs go tool covdata and gh in the
// repository holding the working directory and keeps the entries of its
// feature files, capability profiles and parallel job partitions.
func newBaseline(t tools) *cobra.Command {
	gh := t.gh
	if gh == nil {
		gh = selection.Command
	}
	return baseline.NewCommand(section(func(c *Config) baseline.Settings { return c.Baseline }), baseline.Repository{
		Root: func(context.Context) (string, error) { return repositoryRoot(t.dir) },
		Tree: baselineTree,
		Changed: func(ctx context.Context, root, commit string) ([]string, error) {
			r, err := repo.Open(ctx, repo.Command, root)
			if err != nil {
				return nil, err //nolint:wrapcheck // repo names the failure
			}
			c, err := r.Changed(ctx, commit, "HEAD")
			if err != nil {
				return nil, err //nolint:wrapcheck // repo names the failure
			}
			return c.Paths, nil
		},
		Ancestry: func(ctx context.Context, root string) ([]string, error) {
			r, err := repo.Open(ctx, repo.Command, root)
			if err != nil {
				return nil, err //nolint:wrapcheck // repo names the failure
			}
			return r.Ancestry(ctx) //nolint:wrapcheck // as above
		},
		FirstParents: func(ctx context.Context, root, commit string) ([]string, error) {
			r, err := repo.Open(ctx, repo.Command, root)
			if err != nil {
				return nil, err //nolint:wrapcheck // repo names the failure
			}
			return r.FirstParents(ctx, commit, selection.Window) //nolint:wrapcheck // as above
		},
		Module:   acceptancerun.Module,
		GH:       gh,
		Go:       t.goTool,
		Commands: t.commands,
	})
}

// newChanged returns changed, which runs gh, git and go list in the
// repository holding the working directory, each query within gitBound,
// and selects from the last pass's commit to HEAD, the test selection finding the
// repository itself; GITHUB_RUN_ID names the deciding run. A capability
// profile's inputs come from the embedded catalogue, the checkout's import
// graph and feature files, and the recorded reads of the newest
// first-parent commit of HEAD that has a record.
func newChanged(t tools) *cobra.Command {
	pl := testselection.Default()
	if t.dir != "" {
		pl.Dir = t.dir
	}
	root := func() (string, error) { return repositoryRoot(t.dir) }
	query := func(ctx context.Context, path string, args, env []string) ([]byte, error) {
		dir, err := root()
		if err != nil {
			return nil, err
		}
		var out bytes.Buffer
		err = command.Run(ctx, t.commands, command.Spec{Path: path, Args: args, Dir: dir, Env: env, Stdout: &out, Bound: gitBound})
		return out.Bytes(), err //nolint:wrapcheck // command names the query
	}
	return changed.NewCommand(section(func(c *Config) changed.Settings { return c.Changed }), changed.Tools{
		GH:  func(ctx context.Context, args ...string) ([]byte, error) { return query(ctx, "gh", args, t.environ()) },
		Git: t.gitIn(root),
		Go: func(ctx context.Context, args ...string) ([]byte, error) {
			return query(ctx, t.goTool, args, append(t.environ(), "GOWORK=off"))
		},
		Selection: func(ctx context.Context, base string) (*testselection.Selection, error) {
			return pl.Selection(ctx, testselection.Settings{Base: base, Head: "HEAD"}) //nolint:wrapcheck // test selection names the failure
		},
		Catalog:  capabilityprofile.Load,
		Checkout: root,
		Graph:    func(ctx context.Context) (*graph.Graph, error) { return t.importGraph(ctx, root) },
		Reads: func(ctx context.Context) (*selection.Maps, error) {
			return t.mainReads(ctx, pl.Git, root, func(ctx context.Context, args ...string) ([]byte, error) {
				return query(ctx, "gh", args, t.environ())
			})
		},
		RunID: t.getenv("GITHUB_RUN_ID"),
	})
}

// getenv returns key's value in t's environment, the last one when it is
// set twice, or "".
func (t tools) getenv(key string) string {
	for _, kv := range slices.Backward(t.environ()) {
		if k, v, ok := strings.Cut(kv, "="); ok && k == key {
			return v
		}
	}
	return ""
}

// newFIPSGate returns fips-gate, reading the run's identity from t's
// environment and the checkout's commit and tree from git in the
// repository holding the working directory.
func newFIPSGate(t tools) *cobra.Command {
	root := func() (string, error) { return repositoryRoot(t.dir) }
	return fipsgate.NewCommand(section(func(c *Config) fipsgate.Settings { return c.FIPSGate }), fipsgate.Tools{
		Getenv: t.getenv,
		Git:    t.gitIn(root),
		Root:   root,
		Now:    time.Now,
	})
}

// newRevision returns revision, reading the run's identity from t's
// environment and the checkout's commit and tree from git in the
// repository holding the working directory.
func newRevision(t tools) *cobra.Command {
	root := func() (string, error) { return repositoryRoot(t.dir) }
	return revision.NewCommand(section(func(c *Config) revision.Settings { return c.Revision }), revision.Tools{
		Getenv: t.getenv,
		Git:    t.gitIn(root),
	})
}

// newMtimes returns mtimes, which runs git in the repository holding the
// working directory.
func newMtimes(t tools) *cobra.Command {
	root := func() (string, error) { return repositoryRoot(t.dir) }
	check := func(cmd *cobra.Command) error {
		_, err := load(cmd)
		return err
	}
	return mtimes.NewCommand(check, mtimes.Tools{Git: t.gitIn(root), Root: root})
}

// gitIn runs git in the directory root returns, each query within
// gitBound, and returns its standard output.
func (t tools) gitIn(root func() (string, error)) func(ctx context.Context, args ...string) (string, error) {
	return func(ctx context.Context, args ...string) (string, error) {
		dir, err := root()
		if err != nil {
			return "", err
		}
		var out bytes.Buffer
		err = command.Run(ctx, t.commands, command.Spec{Path: t.git, Args: append([]string{"-C", dir}, args...), Stdout: &out, Bound: gitBound})
		return out.String(), err //nolint:wrapcheck // command names the git query
	}
}

// section returns a function that loads a command's settings and returns
// the part of them that pick selects.
func section[S any](pick func(*Config) S) func(*cobra.Command) (S, error) {
	return func(cmd *cobra.Command) (S, error) {
		c, err := load(cmd)
		if err != nil {
			var zero S
			return zero, err
		}
		return pick(c), nil
	}
}

// ErrConfig is returned for settings that do not load.
var ErrConfig = errors.New("config")

// load reads the settings of cmd. Only setting flags bind: --config,
// --help, --version, test selection's --explain, progress's --once and bootstrap's
// --check are not settings, and UnmarshalExact would reject them as
// unknown keys. A flag annotated with testselection.SettingKey binds the key it
// names, so select-tests's --base is select-tests.base and run's --tags run.tags, and a
// flag of a command under one of sections binds the key below that
// section.
func load(cmd *cobra.Command) (*Config, error) {
	v := viper.New()
	var bindErr error
	prefix := ""
	for c := cmd; c.HasParent(); c = c.Parent() {
		if !c.Parent().HasParent() && slices.Contains(sections, c.Name()) {
			prefix = c.Name() + "."
		}
	}
	cmd.Flags().VisitAll(func(fl *pflag.Flag) {
		key := prefix + fl.Name
		if keys := fl.Annotations[testselection.SettingKey]; len(keys) == 1 {
			key = keys[0]
		} else if fl.Name == "config" || fl.Name == "help" || fl.Name == "version" || fl.Name == "explain" || fl.Name == "once" || fl.Name == "check" {
			return
		}
		bindErr = errors.Join(bindErr, v.BindPFlag(key, fl))
	})
	if bindErr != nil {
		return nil, fmt.Errorf("%w: bind flags: %w", ErrConfig, bindErr)
	}
	v.SetEnvPrefix(EnvPrefix)
	v.SetEnvKeyReplacer(strings.NewReplacer("-", "_", ".", "_"))
	v.AutomaticEnv()
	if file, _ := cmd.Flags().GetString("config"); file != "" {
		v.SetConfigFile(file)
		v.SetConfigType("yaml")
		if err := v.ReadInConfig(); err != nil {
			return nil, fmt.Errorf("%w: read %s: %w", ErrConfig, file, err)
		}
	}
	var c Config
	if err := v.UnmarshalExact(&c); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrConfig, err)
	}
	return &c, nil
}

// newMaps returns maps with reads, fetch, landed and publish from readmap,
// which read the tested packages of the repository holding the working
// directory and fetch with gh there, and check from drift; they share the
// maps section.
func newMaps() *cobra.Command {
	load := section(func(c *Config) readmap.Settings { return c.Maps })
	checker := drift.Default()
	cmd := readmap.NewCommand(load, mapsRepository(checker))
	cmd.AddCommand(drift.NewCommand(func(cmd *cobra.Command) (drift.Settings, error) {
		s, err := load(cmd)
		return drift.Settings{Directory: s.Directory, MaxAge: s.MaxAge}, err
	}, checker))
	return cmd
}

// mapsRepository reads, through checker, the repository holding its
// directory: the tested packages, the read map of a commit or its newest
// first parent that has one, as test selection finds it, and the pull-request run
// that tested a commit's tree.
func mapsRepository(checker drift.Checker) readmap.Repository {
	open := func(ctx context.Context) (*repo.Repo, error) {
		r, err := repo.Open(ctx, checker.Git, checker.Dir)
		if err != nil {
			return nil, err //nolint:wrapcheck // repo names the failure
		}
		return r, nil
	}
	return readmap.Repository{
		Tested: func(ctx context.Context) ([]string, error) {
			r, err := open(ctx)
			if err != nil {
				return nil, err
			}
			return checker.Tested(ctx, r.Root)
		},
		Catalogue: func(context.Context) ([]string, error) {
			tree, err := baselineTree("")
			if err != nil {
				return nil, err
			}
			return append(tree.CapabilityProfiles, tree.ParallelJobPartitions...), nil
		},
		Fetch: func(ctx context.Context, commit string) (*selection.Maps, error) {
			r, err := open(ctx)
			if err != nil {
				return nil, err
			}
			commits, err := r.FirstParents(ctx, commit, selection.Window)
			if err != nil {
				return nil, err //nolint:wrapcheck // repo names the failure
			}
			return selection.Fetch(ctx, checker.GH(r.Root), commits)
		},
		Landed: func(ctx context.Context, commit string) (*selection.Record, error) {
			r, err := open(ctx)
			if err != nil {
				return nil, err
			}
			return selection.Landed(ctx, checker.GH(r.Root), commit) //nolint:wrapcheck // maps names the failure
		},
		Wait: readmap.WaitTools{
			GH: func(ctx context.Context) (selection.GH, error) {
				r, err := open(ctx)
				if err != nil {
					return nil, err
				}
				return checker.GH(r.Root), nil
			},
			Getenv: os.Getenv, Now: time.Now, Sleep: gocache.Sleep,
		},
	}
}

// importGraph lists the import graph of the repository root names, each
// go list within gitBound.
func (t tools) importGraph(ctx context.Context, root func() (string, error)) (*graph.Graph, error) {
	dir, err := root()
	if err != nil {
		return nil, err
	}
	g, err := graph.Load(ctx, func(ctx context.Context, dir string, env []string, args ...string) ([]byte, error) {
		var out bytes.Buffer
		err := command.Run(ctx, t.commands, command.Spec{
			Path: t.goTool, Args: args, Dir: dir, Env: append(t.environ(), env...), Stdout: &out, Bound: gitBound,
		})
		if err != nil {
			return nil, fmt.Errorf("go list: %w", err)
		}
		return out.Bytes(), nil
	}, dir)
	if err != nil {
		return nil, fmt.Errorf("the import graph: %w", err)
	}
	return g, nil
}

// mainReads are the recorded reads of the newest of HEAD and its
// first-parent ancestors that has a record: main's, for a scheduled run.
func (t tools) mainReads(ctx context.Context, git repo.Git, root func() (string, error), gh selection.GH) (*selection.Maps, error) {
	dir, err := root()
	if err != nil {
		return nil, err
	}
	r, err := repo.Open(ctx, git, dir)
	if err != nil {
		return nil, fmt.Errorf("main's recorded reads: %w", err)
	}
	commits, err := r.FirstParents(ctx, "HEAD", selection.Window)
	if err != nil {
		return nil, fmt.Errorf("main's recorded reads: %w", err)
	}
	m, err := selection.Fetch(ctx, gh, commits)
	if err != nil {
		return nil, fmt.Errorf("main's recorded reads: %w", err)
	}
	return m, nil
}
