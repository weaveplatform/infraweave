package providertest

import (
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// Rule is one recorded answer: a command of the tool CLI whose arguments,
// joined by spaces, hold every substring of Match.
type Rule struct {
	CLI    string   `json:"cli"`
	Match  []string `json:"match"`
	Stdout string   `json:"stdout"`
	Stderr string   `json:"stderr"`
	Exit   int      `json:"exit"`
}

// Recorded is a command.Runner that answers each command with the first
// rule that matches it, and fails the test on a command no rule matches,
// which then exits 2. It keeps every command and what each wrote to its
// standard input, such as the documents kubectl applies.
type Recorded struct {
	tb testing.TB

	mu       sync.Mutex
	rules    []Rule
	commands []string
	stdin    []string
}

// NewRecorded returns a Recorded answering with rules.
func NewRecorded(tb testing.TB, rules ...Rule) *Recorded {
	tb.Helper()
	return &Recorded{tb: tb, rules: rules}
}

// LoadRecorded returns a Recorded answering with the rules of the JSON
// file at path, a list of rules.
func LoadRecorded(tb testing.TB, path string) *Recorded {
	tb.Helper()
	raw, err := repofiles.Read(tb, path)
	if err != nil {
		tb.Fatalf("read the recorded answers: %v", err)
	}
	var rules []Rule
	if err := json.Unmarshal(raw, &rules); err != nil {
		tb.Fatalf("read the recorded answers %s: %v", path, err)
	}
	return NewRecorded(tb, rules...)
}

// Set replaces the rules, as a subject's Arrange does for each scene.
func (r *Recorded) Set(rules ...Rule) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rules = rules
}

// Commands are the commands answered, in order, each its tool's base name
// and its arguments joined by spaces.
func (r *Recorded) Commands() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.commands...)
}

// Stdin is what each command given a standard input read from it, in
// order.
func (r *Recorded) Stdin() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.stdin...)
}

// Start answers s at once.
func (r *Recorded) Start(s command.Spec) (command.Process, error) {
	name := strings.TrimSuffix(filepath.Base(s.Path), ".exe")
	argv := strings.Join(s.Args, " ")
	var input string
	if s.Stdin != nil {
		raw, err := io.ReadAll(s.Stdin)
		if err != nil {
			return nil, fmt.Errorf("read %s's standard input: %w", name, err)
		}
		input = string(raw)
	}
	r.mu.Lock()
	r.commands = append(r.commands, name+" "+argv)
	if s.Stdin != nil {
		r.stdin = append(r.stdin, input)
	}
	rules := r.rules
	r.mu.Unlock()
	for _, rule := range rules {
		if rule.CLI == name && matches(argv, rule.Match) {
			write(s.Stdout, rule.Stdout)
			write(s.Stderr, rule.Stderr)
			return exited(rule.Exit), nil
		}
	}
	r.tb.Errorf("unexpected command: %s %s", name, argv)
	write(s.Stderr, "unexpected command")
	return exited(2), nil
}

func matches(argv string, parts []string) bool {
	for _, p := range parts {
		if !strings.Contains(argv, p) {
			return false
		}
	}
	return true
}

func write(w io.Writer, s string) {
	if w != nil && s != "" {
		_, _ = io.WriteString(w, s)
	}
}

// done is a command that has exited.
type done struct{ err error }

func exited(code int) done {
	if code == 0 {
		return done{}
	}
	return done{err: &command.ExitError{Code: code}}
}

var closed = func() chan struct{} {
	ch := make(chan struct{})
	close(ch)
	return ch
}()

func (d done) Done() <-chan struct{} { return closed }

func (d done) Wait() error { return d.err }

func (d done) Terminate(time.Duration, time.Duration) error { return nil }
