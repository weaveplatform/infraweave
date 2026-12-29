package chat

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/testcontainers/testcontainers-go/log"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/chat/front"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/chat/workbench"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// DefaultResultDirectory is where the result files go, below the checkout,
// where Git ignores them.
const DefaultResultDirectory = "test/acceptance/out/chat"

// Settings are the chat command's settings, the chat section of
// infraweave-lab's configuration.
type Settings struct {
	// Service is slack or teams.
	Service string `mapstructure:"service"`
	// PublicURL is the operator's own public address, which leads to Listen.
	PublicURL string `mapstructure:"public-url"`
	Listen    string `mapstructure:"listen"`
	// ResultDirectory is where the result file goes.
	ResultDirectory string `mapstructure:"result-directory"`
}

var (
	// ErrSettings is returned for settings that cannot be.
	ErrSettings = errors.New("chat")
	// ErrFailed is returned for a check with a step that failed.
	ErrFailed = errors.New("the check did not pass")
)

// Tools are what the command reaches the machine through.
type Tools struct {
	Commands command.Runner
	Environ  func() []string
	Getenv   func(string) string
	// Checkout answers the directory of the checkout and its commit.
	Checkout func(context.Context) (root, commit string, err error)
	// Quick makes a public address, and Own takes the operator's.
	Quick workbench.Address
	Own   func(public string) workbench.Address
	// Operator is who answers.
	Operator func() (Operator, error)
	Now      func() time.Time
	// Sections are further sections of the server's configuration, which name
	// a service other than the real one.
	Sections map[string]map[string]any
}

// NewCommand returns the chat command; load reads its settings.
func NewCommand(load func(*cobra.Command) (Settings, error), t Tools) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "chat",
		Short: "Check the Slack or Microsoft Teams integration against the real service, with a person",
		Long: "chat proves the integration with a real Slack workspace or Microsoft Teams team.\n" +
			"It builds infraweave from the checkout and runs it on this machine with\n" +
			"PostgreSQL, object storage, a Git server and a worker, gives it a public HTTPS\n" +
			"address, and leads you through the check one instruction at a time: connect the\n" +
			"service, be refused without access, follow a stack, see a run's message change,\n" +
			"confirm the run, and remove the app again. It checks each result itself where\n" +
			"infraweave's API can tell, and asks you only about what the service shows.\n\n" +
			"It needs Docker, Go and a person at a terminal, and fails without one, so it\n" +
			"never runs in CI. docs/implementation/slack.md and teams.md say what the service\n" +
			"needs beforehand. The credentials come from the terminal, which does not show the\n" +
			"secrets, or from LAB_SLACK_CLIENT_ID, LAB_SLACK_CLIENT_SECRET,\n" +
			"LAB_SLACK_SIGNING_SECRET, LAB_TEAMS_TENANT_ID, LAB_TEAMS_APP_ID and\n" +
			"LAB_TEAMS_CLIENT_SECRET, never from a flag or a file.\n\n" +
			"The result file names no workspace, tenant, team, channel or person, so it can be\n" +
			"published. Everything the command started is removed when it ends, also after a\n" +
			"failure or an interrupt.",
		Example: "  infraweave-lab chat --service slack\n" +
			"  infraweave-lab chat --service teams --public-url https://chat.example.com --listen 127.0.0.1:8099",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			s, err := load(cmd)
			if err != nil {
				return err
			}
			return Run(cmd.Context(), s, t)
		},
	}
	cmd.Flags().String("service", "", "Service to check.\n"+
		"Values: slack or teams.\n"+
		"Default: none; it is required.\n"+
		"When: always.")
	cmd.Flags().String("public-url", "", "Public address of your own that leads to --listen, in place of a quick tunnel.\n"+
		"Values: an https origin without a path, such as https://chat.example.com.\n"+
		"Default: none: a cloudflared quick tunnel, whose address is another one each time.\n"+
		"When: to keep one address, so the app at the service need not change between\n"+
		"checks, or where quick tunnels are blocked. --listen is needed with it.")
	cmd.Flags().String("listen", "", "Address of this machine that --public-url leads to.\n"+
		"Values: an address of 127.0.0.1 with a port, such as 127.0.0.1:8099.\n"+
		"Default: none: a free port, for the quick tunnel.\n"+
		"When: with --public-url, and only then.")
	cmd.Flags().String("result-directory", "", "Directory the result file is written to, as <service>-<UTC time>.md.\n"+
		"Values: a directory, which is made when it does not exist.\n"+
		"Default: "+DefaultResultDirectory+" in the checkout, which Git ignores.\n"+
		"When: to keep the result elsewhere.")
	return cmd
}

// address answers how the public address is made, and the port it leads to
// unless any will do.
func (t Tools) address(s Settings) (workbench.Address, string, error) {
	if s.PublicURL == "" && s.Listen == "" {
		return t.Quick, "", nil
	}
	u, err := url.Parse(s.PublicURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.User != nil {
		return nil, "", fmt.Errorf("%w: --public-url has to be an https origin, such as https://chat.example.com", ErrSettings)
	}
	host, port, err := net.SplitHostPort(s.Listen)
	if n, convErr := strconv.ParseUint(port, 10, 16); err != nil || convErr != nil || n == 0 || host != "127.0.0.1" {
		return nil, "", fmt.Errorf("%w: --listen has to be an address of 127.0.0.1 with a port, such as 127.0.0.1:8099", ErrSettings)
	}
	return t.Own("https://" + u.Host), port, nil
}

// bench is a workbench as a walk sees it.
type bench struct{ *workbench.Bench }

func (b bench) Requests() []front.Request { return b.Front.Requests() }
func (b bench) Hold(d time.Duration)      { b.Front.Hold(d) }

// Run checks the service that s names, and fails unless every step passed or
// had nothing to see. The result file is written once the first step begins.
func Run(ctx context.Context, s Settings, t Tools) (err error) {
	service, ok := services[s.Service]
	if !ok {
		return fmt.Errorf("%w: --service has to be slack or teams", ErrSettings)
	}
	address, port, err := t.address(s)
	if err != nil {
		return err
	}
	op, err := t.Operator()
	if err != nil {
		return err
	}
	root, commit, err := t.Checkout(ctx)
	if err != nil {
		return err
	}
	dir := s.ResultDirectory
	if dir == "" {
		dir = filepath.Join(root, filepath.FromSlash(DefaultResultDirectory))
	}
	files, err := uploads(dir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.RemoveAll(files)) }()
	// The container library names each container on standard error, which
	// would stand between the instructions.
	log.SetDefault(log.NewNoopLogger())
	w := &walk{op: op, getenv: t.Getenv, patience: usual, directory: files, service: service}
	op.Say("Setting up infraweave for the check of " + service.name + ". This takes some minutes. Ctrl-C ends the check at any time and removes everything.")
	b, err := workbench.Start(ctx, workbench.Options{
		Root: root, Environ: t.Environ(), Commands: t.Commands, Settings: t.Sections, Address: address, Port: port,
		Progress: func(doing string) { op.Say(doing + " …") },
	})
	if err != nil {
		return err //nolint:wrapcheck // names what did not start
	}
	defer func() { //nolint:contextcheck // the removal outlives an interrupt
		op.Say("Removing what this check started …")
		err = errors.Join(err, b.Close())
	}()
	w.in = bench{b}
	return w.check(ctx, commit, dir, t.Now())
}

// uploads makes the directory for the files the operator uploads. It is
// beside the results, because a file dialogue seldom shows the system's
// temporary directory.
func uploads(dir string) (string, error) {
	err := os.MkdirAll(dir, 0o750)
	if err == nil {
		dir, err = os.MkdirTemp(dir, "upload-")
	}
	if err != nil {
		return "", fmt.Errorf("the result directory: %w", err)
	}
	return dir, nil
}

// check runs the steps and writes the result, also when the operator ends it
// early.
func (w *walk) check(ctx context.Context, commit, dir string, now time.Time) error {
	lines, walkErr := w.through(ctx, w.steps())
	path, err := report{service: w.service.name, commit: commit, at: now, lines: lines}.write(dir)
	if err != nil {
		return errors.Join(w.scrub.ScrubError(walkErr), err)
	}
	w.op.Say("The result is in " + path)
	w.op.Say("What you made at " + w.service.name + " is still there. " + w.service.left)
	if walkErr != nil {
		return w.scrub.ScrubError(walkErr) //nolint:wrapcheck // the interrupt or the terminal's failure, scrubbed
	}
	for _, l := range lines {
		if l.result == failed || l.result == notRun {
			return fmt.Errorf("%w: see %s", ErrFailed, path)
		}
	}
	return nil
}
