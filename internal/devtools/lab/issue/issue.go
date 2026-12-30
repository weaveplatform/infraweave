package issue

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/status"
)

// Settings are issue's settings, the issue section of infraweave-lab's
// configuration.
type Settings struct {
	// Title is the issue's exact title, such as "local-machine ·
	// vcs-provider-integration failed on github".
	Title string `mapstructure:"title"`
	// Result is the run's result.json.
	Result string `mapstructure:"result"`
	// Directory is a whole cloud run's directory: each capability profile
	// whose profiles/<capability-profile>/result.json did not pass gets an
	// issue of its own.
	Directory string `mapstructure:"directory"`
	// TitlePrefix starts the title of each issue Directory files, which
	// ends "<capability-profile> failed".
	TitlePrefix string `mapstructure:"title-prefix"`
}

// ErrIssue is returned for an issue that cannot be filed.
var ErrIssue = errors.New("issue")

// ghBound bounds each gh call.
const ghBound = 2 * time.Minute

// errorLine bounds the part of a phase's error the body quotes.
const errorLine = 300

// Tools are what issue runs gh through and reads the run from.
type Tools struct {
	Commands command.Runner
	GH       string
	Getenv   func(string) string
}

// Body renders r as the issue's text. A result that could not be read
// still files the issue, naming why.
func Body(r *journal.Result, readErr error, getenv func(string) string) string {
	var b strings.Builder
	run := getenv("GITHUB_SERVER_URL") + "/" + getenv("GITHUB_REPOSITORY") + "/actions/runs/" + getenv("GITHUB_RUN_ID")
	if readErr != nil || r == nil {
		fmt.Fprintf(&b, "The run failed before it wrote its result: %s\n\nRun: %s\n", firstLine(fmt.Sprint(readErr)), run)
		return b.String()
	}
	name := r.CapabilityProfile + " run"
	if r.VersionControlProvider != "" {
		name += " on " + r.VersionControlProvider
	}
	if r.ChatService != "" {
		name += " on " + r.ChatService
	}
	fmt.Fprintf(&b, "The %s failed at %s: %s\n\n", name, r.Revision, run)
	var failed []journal.Phase
	for _, p := range r.Phases {
		if !p.Passed {
			failed = append(failed, p)
		}
	}
	switch {
	case len(failed) > 0:
		b.WriteString("Failed:\n\n")
		for _, p := range failed {
			fmt.Fprintf(&b, "- `%s`: %s\n", p.Name, phaseOutcome(p))
		}
	case r.Error != "":
		fmt.Fprintf(&b, "Error:\n\n```\n%s\n```\n", firstLine(r.Error))
	case r.Skipped != "":
		fmt.Fprintf(&b, "Skipped: %s\n", firstLine(r.Skipped))
	}
	if r.CleanupError != "" {
		fmt.Fprintf(&b, "\nThe cleanup failed too:\n\n```\n%s\n```\n", firstLine(r.CleanupError))
	}
	b.WriteString("\nThe run's artifacts keep its evidence and each phase's records.\n")
	return b.String()
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > errorLine {
		s = s[:errorLine] + "..."
	}
	if s == "" {
		return "no error recorded"
	}
	return s
}

// File comments body on the open issue titled title, or opens one, and
// writes gh's output to out.
func File(ctx context.Context, t Tools, title, body string, out io.Writer) error {
	var listed bytes.Buffer
	if err := command.Run(ctx, t.Commands, command.Spec{
		Path: t.GH, Args: []string{"issue", "list", "--state", "open", "--search", strconv.Quote(title) + " in:title", "--json", "number,title"},
		Stdout: &listed, Bound: ghBound, Label: "gh issue list",
	}); err != nil {
		return fmt.Errorf("%w: %w", ErrIssue, err)
	}
	var open []struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
	}
	if err := json.Unmarshal(listed.Bytes(), &open); err != nil {
		return fmt.Errorf("%w: gh issue list: %w", ErrIssue, err)
	}
	args := []string{"issue", "create", "--title", title, "--body-file", "-"}
	for _, i := range open {
		if i.Title == title {
			args = []string{"issue", "comment", strconv.Itoa(i.Number), "--body-file", "-"}
			break
		}
	}
	if err := command.Run(ctx, t.Commands, command.Spec{
		Path: t.GH, Args: args, Stdin: strings.NewReader(body), Stdout: out, Bound: ghBound, Label: "gh issue " + args[1],
	}); err != nil {
		return fmt.Errorf("%w: %w", ErrIssue, err)
	}
	return nil
}

// NewCommand returns issue; load reads its settings.
func NewCommand(load func(*cobra.Command) (Settings, error), t Tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "issue",
		Short: "Open or comment on the issue that tracks a scheduled job's failures",
		Long: "issue files a failed run: it comments on the open issue whose title is --title\n" +
			"exactly, or opens one with that title. The text names the run's capability\n" +
			"profile and version control provider, its commit, the Actions run, and each phase that failed with the first\n" +
			"line of its error or why it was skipped, or the run's own skip reason, from the run's --result. A result it cannot read still files\n" +
			"the issue, naming why. It runs gh, which reads GH_TOKEN and GH_REPO.",
		Example: "  infraweave-lab issue --title \"local-machine · vcs-provider-integration failed on github\" --result \"$RUNNER_TEMP/vcs/result.json\"",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.Directory != "" {
				if s.Title != "" || s.Result != "" || s.TitlePrefix == "" {
					return fmt.Errorf("%w: --directory takes --title-prefix, not --title or --result", ErrIssue)
				}
				return FileDirectory(cmd.Context(), t, s.Directory, s.TitlePrefix, cmd.OutOrStdout())
			}
			if s.Title == "" || s.Result == "" {
				return fmt.Errorf("%w: --title and --result are required, or --directory and --title-prefix", ErrIssue)
			}
			var r journal.Result
			readErr := journal.ReadJSON(s.Result, &r)
			return File(cmd.Context(), t, s.Title, Body(&r, readErr, t.Getenv), cmd.OutOrStdout())
		},
	}
	cmd.Flags().String("title", "", "The issue's exact title.\n"+
		"Values: a title, such as \"local-machine · vcs-provider-integration failed on github\";\n"+
		"one open issue of it is commented on, and with none one is opened.\n"+
		"Default: none; required without --directory.\n"+
		"When: for one run's result.")
	cmd.Flags().String("result", "", "The failed run's result.json.\n"+
		"Values: a path; one that cannot be read still files the issue.\n"+
		"Default: none; required without --directory.\n"+
		"When: for one run's result.")
	cmd.Flags().String("directory", "", "A whole cloud run's directory, whose capability profiles that did not pass each\n"+
		"get an issue titled <--title-prefix><capability-profile> failed.\n"+
		"Values: a path holding result.json and profiles/<capability-profile>/result.json; a\n"+
		"run that failed before any capability profile wrote a result files one issue,\n"+
		"<--title-prefix>managed-cloud-platform failed, from its own result.json.\n"+
		"Default: none: --title and --result name the one issue.\n"+
		"When: after a failed managed-cloud-platform run, in place of --title and --result.")
	cmd.Flags().String("title-prefix", "", "The start of each title --directory files.\n"+
		"Values: text, such as \"aws · \".\n"+
		"Default: none; required with --directory.\n"+
		"When: with --directory.")
	return cmd
}

// wholeRun is the name in the title of the issue a whole cloud run files
// when it failed before any capability profile wrote a result.
const wholeRun = "managed-cloud-platform"

// FileDirectory files one issue for each capability profile of the whole
// cloud run in dir whose profiles/<capability-profile>/result.json did not
// pass, titled prefix + "<capability-profile> failed". A run that holds no
// capability profile's result failed before any ran, so it files one
// issue from dir's own result.json instead: without it such a failure
// would file nothing.
func FileDirectory(ctx context.Context, t Tools, dir, prefix string, out io.Writer) error {
	entries, err := os.ReadDir(filepath.Join(dir, status.ProfilesDirectory))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: %w", ErrIssue, err)
	}
	var run journal.Result
	runErr := journal.ReadJSON(filepath.Join(dir, journal.ResultFile), &run)
	var errs []error
	results := 0
	for _, e := range entries {
		file := filepath.Join(dir, status.ProfilesDirectory, e.Name(), journal.ResultFile)
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
			continue
		}
		results++
		var r journal.Result
		readErr := journal.ReadJSON(file, &r)
		if readErr == nil && r.Passed {
			continue
		}
		errs = append(errs, File(ctx, t, prefix+e.Name()+" failed", withRun(Body(&r, readErr, t.Getenv), run), out))
	}
	if results == 0 {
		return File(ctx, t, prefix+wholeRun+" failed", Body(&run, runErr, t.Getenv), out)
	}
	return errors.Join(errs...)
}

// phaseOutcome is the first line of p's error, or why it was skipped: a
// phase skipped after an earlier failure records no error of its own.
func phaseOutcome(p journal.Phase) string {
	if p.Error == "" && p.Skipped != "" {
		return "skipped: " + firstLine(p.Skipped)
	}
	return firstLine(p.Error)
}

// withRun is body followed by the first line of the whole run's own error,
// from run, the run directory's result.json, when it holds one: a
// capability profile skipped because the run failed before it names only
// that it was skipped.
func withRun(body string, run journal.Result) string {
	if run.Error == "" {
		return body
	}
	return body + fmt.Sprintf("\nThe run failed:\n\n```\n%s\n```\n", firstLine(run.Error))
}
