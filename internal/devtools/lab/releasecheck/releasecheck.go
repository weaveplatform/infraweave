package releasecheck

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

// ErrRelease is returned for a release that may not be merged yet, or one
// the settings do not name.
var ErrRelease = errors.New("release check")

// dispatch runs every cloud capability profile on main as before a release.
const dispatch = "gh workflow run cloud-hosting-environments.yml --ref main -f cadence=pre-release"

// pageSize is GitHub's largest page of a commit's statuses.
const pageSize = 100

const success = "success"

// Settings are release-check's settings, the release-check section of
// infraweave-lab's configuration.
type Settings struct {
	// Base and Head are the pull request's commits, and HeadRef its head
	// branch.
	Base    string `mapstructure:"base"`
	Head    string `mapstructure:"head"`
	HeadRef string `mapstructure:"head-ref"`
	// Summary is a file the verdict is appended to.
	Summary string `mapstructure:"summary"`
}

// Tools are what the check reads through: git and gh run in the repository
// and return their standard output.
type Tools struct {
	Git    func(ctx context.Context, args ...string) (string, error)
	GH     func(ctx context.Context, args ...string) ([]byte, error)
	Getenv func(string) string
}

// Required are the commit statuses a release's base must carry, sorted: one
// for each capability profile of a cloud hosting environment in the
// checkout's catalogue.
func Required() ([]string, error) {
	c, err := capabilityprofile.Load()
	if err != nil {
		return nil, err //nolint:wrapcheck // names the file
	}
	var out []string
	for _, d := range c.Definitions() {
		if env, _ := capabilityprofile.SplitID(d.ID()); env != capabilityprofile.HostingEnvironmentLocalMachine {
			out = append(out, "cloud/"+d.ID())
		}
	}
	slices.Sort(out)
	return out, nil
}

// Check returns the verdict on the pull request s names, as Markdown. The
// catalogue is the checkout's, which is the base's once the pull request is
// known to change release-please's files alone.
func Check(ctx context.Context, s Settings, t Tools) (string, error) {
	if s.Base == "" || s.Head == "" || s.HeadRef == "" {
		return "", fmt.Errorf("%w: --base, --head and --head-ref are required", ErrRelease)
	}
	if !testselection.IsReleasePullRequest(s.HeadRef) {
		return "not a release pull request\n", nil
	}
	if err := onlyReleaseFiles(ctx, s, t); err != nil {
		return "", err
	}
	required, err := Required()
	if err != nil {
		return "", err
	}
	posted, err := statuses(ctx, s.Base, t)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	var wrong []string
	fmt.Fprintf(&b, "Every cloud capability profile passed on `%s`:\n\n", s.Base)
	for _, c := range required {
		p, ok := posted[c]
		switch {
		case !ok:
			wrong = append(wrong, c+": missing")
		case p.State != success:
			wrong = append(wrong, c+": "+p.State)
		default:
			fmt.Fprintf(&b, "- `%s`: %s\n", c, p.TargetURL)
		}
	}
	if len(wrong) > 0 {
		return "", fmt.Errorf("%w: not every cloud capability profile passed on the base commit %s:\n%s\nrun them on main, then run this job again:\n%s",
			ErrRelease, s.Base, strings.Join(wrong, "\n"), dispatch)
	}
	return b.String(), nil
}

func onlyReleaseFiles(ctx context.Context, s Settings, t Tools) error {
	out, err := t.Git(ctx, "diff", "--name-only", "-z", s.Base+"..."+s.Head)
	if err != nil {
		return fmt.Errorf("%w: the changed files: %w", ErrRelease, err)
	}
	changed := strings.FieldsFunc(out, func(r rune) bool { return r == 0 })
	if len(changed) == 0 {
		return fmt.Errorf("%w: the pull request changes no file", ErrRelease)
	}
	others := slices.DeleteFunc(changed, testselection.IsReleaseFile)
	if len(others) > 0 {
		return fmt.Errorf("%w: the pull request changes files that are not release-please's: %s", ErrRelease, strings.Join(others, ", "))
	}
	return nil
}

// posted is a commit's newest status of one context.
type posted struct {
	Context   string `json:"context"`
	State     string `json:"state"`
	TargetURL string `json:"target_url"` //nolint:tagliatelle // GitHub's key
}

func statuses(ctx context.Context, commit string, t Tools) (map[string]posted, error) {
	repository := t.Getenv("GITHUB_REPOSITORY")
	if repository == "" {
		return nil, fmt.Errorf("%w: GITHUB_REPOSITORY is not set", ErrRelease)
	}
	out, err := t.GH(ctx, "api", fmt.Sprintf("repos/%s/commits/%s/status?per_page=%d", repository, commit, pageSize))
	if err != nil {
		return nil, fmt.Errorf("%w: the statuses of %s: %w", ErrRelease, commit, err)
	}
	var combined struct {
		Total    int      `json:"total_count"` //nolint:tagliatelle // GitHub's key
		Statuses []posted `json:"statuses"`
	}
	if err := json.Unmarshal(out, &combined); err != nil {
		return nil, fmt.Errorf("%w: the statuses of %s: %w", ErrRelease, commit, err)
	}
	if combined.Total > len(combined.Statuses) {
		return nil, fmt.Errorf("%w: %s has %d statuses, more than the %d read", ErrRelease, commit, combined.Total, len(combined.Statuses))
	}
	all := make(map[string]posted, len(combined.Statuses))
	for _, p := range combined.Statuses {
		all[p.Context] = p
	}
	return all, nil
}

// NewCommand returns release-check; load reads its settings.
func NewCommand(load func(*cobra.Command) (Settings, error), t Tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "release-check",
		Short: "Check that every cloud capability profile passed on a release's base commit",
		Long: "release-check passes release-please's pull request when it changes only\n" +
			"release-please's files and its base commit carries the commit status\n" +
			"cloud/<hosting-environment>/<capability-profile> in state success for every\n" +
			"capability profile of the cloud hosting environments. Otherwise it fails, naming\n" +
			"each file or status and the command that runs the capability profiles. Only runs\n" +
			"on main post those statuses, so a run of a cloud-run/* branch never counts.\n\n" +
			"On any other pull request it prints \"not a release pull request\" and passes.\n" +
			"It runs git, and gh, which reads GH_TOKEN; GITHUB_REPOSITORY names the repository.",
		Example: "  infraweave-lab release-check --base \"$BASE\" --head \"$HEAD\" --head-ref \"$HEAD_REF\" \\\n" +
			"    --summary \"$GITHUB_STEP_SUMMARY\"",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			verdict, err := Check(cmd.Context(), s, t)
			if err != nil {
				return err
			}
			if _, err := fmt.Fprint(cmd.OutOrStdout(), verdict); err != nil {
				return err //nolint:wrapcheck // a write to the command's output
			}
			return appendTo(s.Summary, verdict)
		},
	}
	cmd.Flags().String("base", "", "The pull request's base commit, whose statuses are read.\n"+
		"Values: a commit SHA.\n"+
		"Default: none; required.\n"+
		"When: always.")
	cmd.Flags().String("head", "", "The pull request's head commit, whose changes since the base are read.\n"+
		"Values: a commit SHA.\n"+
		"Default: none; required.\n"+
		"When: always.")
	cmd.Flags().String("head-ref", "", "The pull request's head branch, which tells whether it is release-please's.\n"+
		"Values: a branch name; release-please's start with release-please--.\n"+
		"Default: none; required.\n"+
		"When: always.")
	cmd.Flags().String("summary", "", "File the verdict is appended to when the check passes.\n"+
		"Values: a path.\n"+
		"Default: none; the verdict only prints.\n"+
		"When: in Actions, as \"$GITHUB_STEP_SUMMARY\".")
	return cmd
}

func appendTo(file, text string) error {
	if file == "" {
		return nil
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // the summary file the caller names
	if err != nil {
		return fmt.Errorf("summary: %w", err)
	}
	_, werr := f.WriteString(text)
	if err := errors.Join(werr, f.Close()); err != nil {
		return fmt.Errorf("summary: %w", err)
	}
	return nil
}
