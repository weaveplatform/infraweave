package issue

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

// Settings are issue's settings, the issue section of infraweave-lab's
// configuration.
type Settings struct {
	// Title is the issue's exact title, such as "local-machine ·
	// vcs-provider-integration failed on github".
	Title string `mapstructure:"title"`
	// Result is the run's result.json.
	Result string `mapstructure:"result"`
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
	fmt.Fprintf(&b, "The %s failed at %s: %s\n\n", name, r.Revision, run)
	var failed []journal.Phase
	for _, p := range r.Phases {
		if !p.Passed {
			failed = append(failed, p)
		}
	}
	if len(failed) > 0 {
		b.WriteString("Failed:\n\n")
		for _, p := range failed {
			fmt.Fprintf(&b, "- `%s`: %s\n", p.Name, firstLine(p.Error))
		}
	} else if r.Error != "" {
		fmt.Fprintf(&b, "Error:\n\n```\n%s\n```\n", firstLine(r.Error))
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
			"line of its error, from the run's --result. A result it cannot read still files\n" +
			"the issue, naming why. It runs gh, which reads GH_TOKEN and GH_REPO.",
		Example: "  infraweave-lab issue --title \"local-machine · vcs-provider-integration failed on github\" --result \"$RUNNER_TEMP/vcs/result.json\"",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			if s.Title == "" || s.Result == "" {
				return fmt.Errorf("%w: --title and --result are required", ErrIssue)
			}
			var r journal.Result
			readErr := journal.ReadJSON(s.Result, &r)
			return File(cmd.Context(), t, s.Title, Body(&r, readErr, t.Getenv), cmd.OutOrStdout())
		},
	}
	cmd.Flags().String("title", "", "The issue's exact title.\n"+
		"Values: a title, such as \"local-machine · vcs-provider-integration failed on github\";\n"+
		"one open issue of it is commented on, and with none one is opened.\n"+
		"Default: none; required.\n"+
		"When: always.")
	cmd.Flags().String("result", "", "The failed run's result.json.\n"+
		"Values: a path; one that cannot be read still files the issue.\n"+
		"Default: none; required.\n"+
		"When: always.")
	return cmd
}
