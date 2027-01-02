package changed

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// NewCommand returns changed; load reads its settings.
func NewCommand(load func(*cobra.Command) (Settings, error), t Tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "changed",
		Short: "Report whether anything a scheduled job covers changed since its last pass",
		Long: "changed decides whether a scheduled job has something to run. It finds the job's\n" +
			"last pass, the newest of the workflow's newest " + strconv.Itoa(Window) + " completed runs on " + Branch + " in which\n" +
			"every job of that name, or matrix leg of it, concluded success, diffs that run's\n" +
			"commit to HEAD, and reports a change when a changed path matches --paths, is an\n" +
			"input of the main-module packages --packages and their tests depend on, or makes\n" +
			"the test selection from the last pass select one of --parallel-job-partitions,\n" +
			"or when the --inputs file differs from the inputs-<job> artifact the last pass\n" +
			"uploaded. With --status-context the last pass is instead the newest of main's newest " + strconv.Itoa(StatusWindow) + "\n" +
			"commits whose combined commit status has that context in state success, which is\n" +
			"how a capability profile that shares its job with others is told apart.\n\n" +
			"Whatever it cannot establish counts as a change, so the job runs: no pass, or a\n" +
			"gh, git or go list failure. It prints its decision as one Markdown line, for the\n" +
			"job summary, and appends run=<true|false> and last-pass=<commit> to --output. It\n" +
			"exits 0 whatever it decides, and 1 only when the settings name no workflow, no\n" +
			"job or nothing the job covers.",
		Example: "  # stress=true: the parallel job partitions its capability profile file declares\n" +
			"  infraweave-lab changed --workflow nightly.yml --job stress=true \\\n" +
			"    --scheduled-run stress --output \"$GITHUB_OUTPUT\"\n\n" +
			"  # vendors=upstream: the release index readers and the indexes it reads\n" +
			"  infraweave-lab changed --workflow vendors-upstream.yml --job vendors=upstream \\\n" +
			"    --scheduled-run vendors-upstream --inputs \"$RUNNER_TEMP/indexes.json\"\n\n" +
			"  # a store package or the next major's image, listed by hand\n" +
			"  infraweave-lab changed --workflow nightly.yml --job postgres=next \\\n" +
			"    --packages ./internal/.../postgres --paths test/deps/images.go",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			d, err := Run(cmd.Context(), s, t)
			if err != nil {
				return err
			}
			if err := Write(cmd.OutOrStdout(), s.name(), d); err != nil {
				return err
			}
			if s.Output == "" {
				return nil
			}
			return appendOutput(s.Output, s.Key, d)
		},
	}
	cmd.Flags().String("workflow", "", "Workflow file whose runs hold the job's passes.\n"+
		"Values: a file name under .github/workflows, such as nightly.yml.\n"+
		"Default: none; required.\n"+
		"When: always.")
	cmd.Flags().String("job", "", "The job's name in the workflow's runs.\n"+
		"Values: a job's name; a matrix job's legs, named it, a space and more, count as it,\n"+
		"as does a job whose name holds it as one of its \" · \"-separated parts, such as postgres=next.\n"+
		"Default: none; required.\n"+
		"When: always.")
	cmd.Flags().String("status-context", "", "Commit status context whose newest success on main is the last pass.\n"+
		"Values: a context, such as cloud/aws/object-storage-drivers; the last pass is the\n"+
		"newest of main's newest "+strconv.Itoa(StatusWindow)+" commits whose combined status has it in state\n"+
		"success. No such commit counts as a change.\n"+
		"Default: none.\n"+
		"When: for a capability profile of a cloud hosting environment, which one job runs\n"+
		"beside others, so no workflow job names its pass; it is refused beside --workflow,\n"+
		"--job and --inputs.")
	cmd.Flags().String("hosting-environment", "", "Hosting environment of the capability profile whose inputs the job covers.\n"+
		"Values: local-machine, aws, azure or gcp.\n"+
		"Default: none.\n"+
		"When: with --capability-profile, for a scheduled run of a catalogue capability profile.")
	cmd.Flags().String("capability-profile", "", "Capability profile whose inputs the job covers, derived from its files, its\n"+
		"Terraform roots and the local modules they name, the feature files it runs, what\n"+
		"its test binary, its provisioned test infrastructure and the shipped binaries\n"+
		"link, and what its test binary read on main.\n"+
		"Values: a capability profile of --hosting-environment.\n"+
		"Default: none.\n"+
		"When: with --hosting-environment; --packages, --paths and\n"+
		"--parallel-job-partitions are refused beside it.")
	cmd.Flags().String("scheduled-run", "", "Scheduled run whose packages, paths and parallel job partitions the capability\n"+
		"profile files declare; a change to a declaring file counts too.\n"+
		"Values: "+strings.Join(capabilityprofile.ScheduledRuns, ", ")+".\n"+
		"Default: none.\n"+
		"When: for a run declared by postgresNext, stress or vendorsUpstream; beside it\n"+
		"--packages, --paths, --parallel-job-partitions, --hosting-environment,\n"+
		"--capability-profile and --status-context are refused.")
	cmd.Flags().StringSlice("packages", nil, "go list patterns whose main-module dependencies, tests included, the job covers.\n"+
		"Values: patterns, comma-separated or repeated, such as ./internal/.../postgres; a change\n"+
		"to a source, test or embedded file, a Go file of their directories, their testdata,\n"+
		"go.mod or go.sum counts.\n"+
		"Default: none.\n"+
		"When: for a job that tests packages and that no capability profile file declares.")
	cmd.Flags().StringSlice("paths", nil, "Paths the job covers beyond its packages.\n"+
		"Values: slash-separated patterns relative to the repository: one ending in / matches\n"+
		"every path below it, any other is matched as path.Match matches.\n"+
		"Default: none.\n"+
		"When: for a file no package lists, such as an image reference.")
	cmd.Flags().StringSlice("parallel-job-partitions", nil, "Parallel job partitions the job runs.\n"+
		"Values: parallel job partition names; a change counts when the test selection from the last\n"+
		"pass selects one of them, or everything.\n"+
		"Default: none.\n"+
		"When: for a job that runs acceptance features and that no capability profile file\n"+
		"declares.")
	cmd.Flags().String("inputs", "", "File of the job's inputs from outside the repository.\n"+
		"Values: a path; it counts as changed when it differs from the one file of the last\n"+
		"pass's inputs-<job> artifact, or when that pass kept none.\n"+
		"Default: none.\n"+
		"When: for a job that reads the network, such as the release indexes\n"+
		"vendors=upstream reads; its run uploads the file as inputs-<job>.")
	cmd.Flags().String("output", "", "File the decision is appended to as <key>=<true|false> and last-pass=<commit>.\n"+
		"Values: a path.\n"+
		"Default: none; only the Markdown line prints.\n"+
		"When: in Actions, as \"$GITHUB_OUTPUT\".")
	cmd.Flags().String("key", "", "Output name the decision is appended to --output under.\n"+
		"Values: a GitHub Actions output name.\n"+
		"Default: run.\n"+
		"When: when one step writes several decisions.")
	return cmd
}

// Write prints d as one Markdown line for the job summary.
func Write(w io.Writer, job string, d Decision) error {
	var line string
	switch {
	case d.Run && d.Pass == nil:
		line = fmt.Sprintf("**%s** runs: %s.", job, strings.Join(d.Reasons, "; "))
	case d.Run:
		line = fmt.Sprintf("**%s** runs: %s. Its last pass: `%s`, %s.", job, strings.Join(d.Reasons, "; "), short(d.Pass.Commit), d.Pass.URL)
	default:
		line = fmt.Sprintf("**%s** has nothing to run: nothing it covers changed since its last pass, `%s`, %s.", job, short(d.Pass.Commit), d.Pass.URL)
	}
	_, err := fmt.Fprintln(w, line)
	return err //nolint:wrapcheck // a write to the command's output
}

// appendOutput appends d to file in GITHUB_OUTPUT's name=value form,
// the decision under key.
func appendOutput(file, key string, d Decision) error {
	if key == "" {
		key = DefaultKey
	}
	pass := ""
	if d.Pass != nil {
		pass = d.Pass.Commit
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // the output file the caller names
	if err != nil {
		return fmt.Errorf("output: %w", err)
	}
	_, werr := fmt.Fprintf(f, "%s=%t\nlast-pass=%s\n", key, d.Run, pass)
	if err := f.Close(); werr == nil && err != nil {
		werr = err
	}
	if werr != nil {
		return fmt.Errorf("output: %w", werr)
	}
	return nil
}

// short is a commit's first twelve characters.
func short(commit string) string {
	if len(commit) > 12 {
		return commit[:12]
	}
	return commit
}
