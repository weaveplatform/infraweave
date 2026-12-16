package reap

import "github.com/weaveplatform/infraweave/internal/devtools/lab/command"

// NewRuns is the gh reader Reap builds from its Tools, for the tests of
// its answers.
func NewRuns(commands command.Runner, gh string, getenv func(string) string) Runs {
	return ghRuns{commands: commands, gh: gh, getenv: getenv}
}
