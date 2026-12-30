package status

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// ErrStatus is returned for a status that cannot be posted.
var ErrStatus = errors.New("status")

// ProfilesDirectory is where a whole cloud run keeps each capability
// profile's records, below the run directory.
const ProfilesDirectory = "profiles"

// DescriptionLimit is GitHub's longest status description, in characters.
const DescriptionLimit = 140

// ghBound bounds each gh call.
const ghBound = 2 * time.Minute

// Commit status states.
const (
	StateSuccess = "success"
	StateFailure = "failure"
)

// Settings are status's settings, the status section of infraweave-lab's
// configuration.
type Settings struct {
	// Result and Context post one status for one result.json.
	Result  string `mapstructure:"result"`
	Context string `mapstructure:"context"`
	// Directory and HostingEnvironment post one status for each capability
	// profile of a whole cloud run's directory.
	Directory          string `mapstructure:"directory"`
	HostingEnvironment string `mapstructure:"hosting-environment"`
	// Commit is the commit the statuses describe.
	Commit string `mapstructure:"commit"`
}

// Tools are what status posts through and reads the run from.
type Tools struct {
	Commands command.Runner
	GH       string
	Getenv   func(string) string
}

// Status is one commit status.
type Status struct {
	Context     string
	State       string
	Description string
}

// Plan reads s and returns the statuses to post, without posting any: an
// error means none should be.
func Plan(s Settings) ([]Status, error) {
	single := s.Result != "" || s.Context != ""
	whole := s.Directory != "" || s.HostingEnvironment != ""
	switch {
	case s.Commit == "":
		return nil, fmt.Errorf("%w: --commit is required", ErrStatus)
	case single == whole:
		return nil, fmt.Errorf("%w: give --result with --context, or --directory with --hosting-environment", ErrStatus)
	case single && (s.Result == "" || s.Context == ""):
		return nil, fmt.Errorf("%w: --result and --context come together", ErrStatus)
	case whole && (s.Directory == "" || s.HostingEnvironment == ""):
		return nil, fmt.Errorf("%w: --directory and --hosting-environment come together", ErrStatus)
	}
	if single {
		var r journal.Result
		if err := journal.ReadJSON(s.Result, &r); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrStatus, err)
		}
		if err := refuseNarrowed(s.Context, r); err != nil {
			return nil, err
		}
		return []Status{decide(s.Context, r, cleanupOf(r))}, nil
	}
	return plan(s)
}

// cleanup is the recorded cleanup of the deployment a result ran on.
type cleanup struct {
	recorded bool
	err      string
}

// cleanupOf is r's own cleanup. A bootstrapped capability profile runs on
// one-time cloud resources and provisions nothing to clean up, so its
// cleanup counts as recorded; a result whose capability profile the
// catalogue does not name needs its cleanup recorded, as one that
// provisions does.
func cleanupOf(r journal.Result) cleanup {
	return cleanup{recorded: r.Cleanup != nil || bootstrapped(r.CapabilityProfile), err: r.CleanupError}
}

// bootstrapped is whether id, <hosting-environment>/<name>, names a
// capability profile of the bootstrapped cloud resources.
func bootstrapped(id string) bool {
	c, err := capabilityprofile.Load()
	if err != nil {
		return false
	}
	d, err := c.ByID(id)
	return err == nil && d.ProvisionedTestInfrastructure == capabilityprofile.InfrastructureBootstrappedCloudResources
}

// plan reads a whole cloud run's directory. The run's own result.json holds
// the cleanup of the one deployment its capability profiles ran on, so a
// directory without it, or with no profile, posts nothing.
func plan(s Settings) ([]Status, error) {
	var run journal.Result
	if err := journal.ReadJSON(filepath.Join(s.Directory, journal.ResultFile), &run); err != nil {
		return nil, fmt.Errorf("%w: the run's own result, which holds the deployment's cleanup: %w", ErrStatus, err)
	}
	entries, err := os.ReadDir(filepath.Join(s.Directory, ProfilesDirectory))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrStatus, err)
	}
	var out []Status
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		var r journal.Result
		if err := journal.ReadJSON(filepath.Join(s.Directory, ProfilesDirectory, e.Name(), journal.ResultFile), &r); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrStatus, err)
		}
		context := "cloud/" + s.HostingEnvironment + "/" + e.Name()
		for _, narrowed := range []journal.Result{r, run} {
			if err := refuseNarrowed(context, narrowed); err != nil {
				return nil, err
			}
		}
		out = append(out, decide(context, r, cleanupOf(run)))
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: %s holds no capability profile's result.json", ErrStatus, filepath.Join(s.Directory, ProfilesDirectory))
	}
	return out, nil
}

// refuseNarrowed fails for a result that selected fewer
// gherkin feature scenarios than its capability profile's file does.
func refuseNarrowed(context string, r journal.Result) error {
	if len(r.Narrowed) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s is narrowed by %s, so it proves less than its status would claim; nothing is posted",
		ErrStatus, context, strings.Join(r.Narrowed, ", "))
}

// decide is the status of result r given the cleanup of its deployment:
// success only for a result that passed with the cleanup recorded clean.
func decide(context string, r journal.Result, c cleanup) Status {
	st := Status{Context: context, State: StateFailure}
	switch {
	case r.Error != "":
		st.Description = firstLine(r.Error)
	case c.err != "":
		st.Description = firstLine(c.err)
	case r.Skipped != "":
		st.Description = "skipped: " + firstLine(r.Skipped)
	case !r.Passed:
		st.Description = "failed"
	case !c.recorded:
		st.Description = "cleanup not recorded"
	default:
		st.State, st.Description = StateSuccess, "passed"
	}
	return st
}

// firstLine is the first line of s, cut to DescriptionLimit characters.
func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if utf8.RuneCountInString(s) > DescriptionLimit {
		s = string([]rune(s)[:DescriptionLimit-3]) + "..."
	}
	return s
}

// Post posts each status of s for its commit and writes a line for each
// to out. It posts none when Plan fails.
func Post(ctx context.Context, t Tools, s Settings, out io.Writer) error {
	repository := t.Getenv("GITHUB_REPOSITORY")
	server := t.Getenv("GITHUB_SERVER_URL")
	run := t.Getenv("GITHUB_RUN_ID")
	if repository == "" || server == "" || run == "" {
		return fmt.Errorf("%w: GITHUB_REPOSITORY, GITHUB_SERVER_URL and GITHUB_RUN_ID name the run a status links to", ErrStatus)
	}
	statuses, err := Plan(s)
	if err != nil {
		return err
	}
	slices.SortFunc(statuses, func(a, b Status) int { return strings.Compare(a.Context, b.Context) })
	target := server + "/" + repository + "/actions/runs/" + run
	var errs []error
	for _, st := range statuses {
		err := command.Run(ctx, t.Commands, command.Spec{
			Path: t.GH, Bound: ghBound, Label: "gh api statuses",
			Args: []string{
				"api", "--method", "POST", "repos/" + repository + "/statuses/" + s.Commit,
				"-f", "state=" + st.State, "-f", "context=" + st.Context, "-f", "description=" + st.Description, "-f", "target_url=" + target,
			},
		})
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", st.Context, err))
			continue
		}
		_, _ = fmt.Fprintf(out, "%s: %s: %s\n", st.Context, st.State, st.Description)
	}
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("%w: %w", ErrStatus, err)
	}
	return nil
}

// NewCommand returns status; load reads its settings.
func NewCommand(load func(*cobra.Command) (Settings, error), t Tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Report cloud capability profiles' results as commit statuses",
		Long: "status posts one commit status for each result: context cloud/<hosting-environment>/<capability-profile>\n" +
			"on --commit, with a link to the Actions run. --result with --context posts one;\n" +
			"--directory with --hosting-environment posts one for each\n" +
			"<directory>/profiles/<capability-profile>/result.json.\n\n" +
			"A status is success only when the result passed and the cleanup of the deployment\n" +
			"it ran on is recorded clean: the result's own Cleanup and CleanupError, or, for a\n" +
			"whole cloud run's profile, the run directory's result.json, whose absence posts\n" +
			"nothing. A capability profile of the bootstrapped cloud resources provisions nothing,\n" +
			"so its result alone decides its status. Otherwise it is failure, its description the first line of the error or of\n" +
			"the cleanup error. A result that was narrowed, by --tags, --features, a\n" +
			"parallel job partition or a dimension such as --worker-pool-cloud, proves less than a status\n" +
			"claims: nothing is posted and the command exits non-zero naming what narrowed it.\n" +
			"It runs gh, which reads GH_TOKEN and GH_REPO, and the job needs statuses: write.",
		Example: "  infraweave-lab status --directory \"$RUNNER_TEMP/aws\" --hosting-environment aws --commit \"$GITHUB_SHA\"\n\n" +
			"  infraweave-lab status --result \"$RUNNER_TEMP/aws/profiles/object-storage-drivers/result.json\" \\\n" +
			"    --context cloud/aws/object-storage-drivers --commit \"$GITHUB_SHA\"",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			return Post(cmd.Context(), t, s, cmd.OutOrStdout())
		},
	}
	cmd.Flags().String("result", "", "A result.json to post one status for.\n"+
		"Values: a path.\n"+
		"Default: none.\n"+
		"When: with --context.")
	cmd.Flags().String("context", "", "The status's context.\n"+
		"Values: cloud/<hosting-environment>/<capability-profile>, or, for a chat\n"+
		"service, local-machine/chat-service-integration/<service>.\n"+
		"Default: none.\n"+
		"When: with --result.")
	cmd.Flags().String("directory", "", "A whole cloud run's directory, whose profiles/<capability-profile>/result.json each get a status.\n"+
		"Values: a path; its own result.json must exist, for it holds the deployment's cleanup.\n"+
		"Default: none.\n"+
		"When: with --hosting-environment.")
	cmd.Flags().String("hosting-environment", "", "Hosting environment the directory's run ran on.\n"+
		"Values: local-machine, aws, azure or gcp; only a cloud's whole run writes the directory this reads.\n"+
		"Default: none.\n"+
		"When: with --directory.")
	cmd.Flags().String("commit", "", "The commit the statuses describe.\n"+
		"Values: a commit SHA.\n"+
		"Default: none; required.\n"+
		"When: always.")
	return cmd
}
