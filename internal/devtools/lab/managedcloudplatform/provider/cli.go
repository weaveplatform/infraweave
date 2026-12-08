package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
)

// stderrLimit caps how much of a failed command's standard error its error
// carries: enough for the cloud's error code and message, not a page of
// debug output.
const stderrLimit = 512

// CLI runs one cloud's command line tools.
type CLI struct {
	// Commands starts the tools; nil is command.Exec.
	Commands command.Runner
	// Environ is the environment every tool starts with, the provider's
	// Environment of the process's; nil is the process's.
	Environ func() []string
	// Redactor scrubs a failure's text before it is returned.
	Redactor *evidence.Redactor
}

func (c CLI) runner() command.Runner {
	if c.Commands != nil {
		return c.Commands
	}
	return command.Exec{}
}

// Run runs name with args within CommandBound and returns its standard
// output and standard error. A command that exits non-zero returns an
// error that is command.ErrExit, with its standard error scrubbed, so the
// caller can tell a cloud's "not found" from a refusal. A tool that cannot
// start or does not answer within the bound is ErrUnavailable: its outcome
// is unknown. Only name and the first argument are named in an error,
// since later arguments carry identifiers.
func (c CLI) Run(ctx context.Context, name string, args ...string) (stdout []byte, stderr string, err error) {
	var out, errOut bytes.Buffer
	spec := command.Spec{Path: name, Args: args, Stdout: &out, Stderr: &errOut, Bound: CommandBound, Label: c.label(name, args)}
	if c.Environ != nil {
		spec.Env = c.Environ()
	}
	runErr := command.Run(ctx, c.runner(), spec)
	if runErr == nil {
		return out.Bytes(), errOut.String(), nil
	}
	scrubbed := c.Redactor.Scrub(errOut.String())
	if errors.Is(runErr, command.ErrExit) {
		detail := strings.TrimSpace(scrubbed)
		if len(detail) > stderrLimit {
			detail = detail[:stderrLimit] + "…"
		}
		if detail != "" {
			detail = ": " + detail
		}
		return out.Bytes(), scrubbed, fmt.Errorf("%s %w%s", spec.Label, runErr, detail)
	}
	return out.Bytes(), scrubbed, fmt.Errorf("%w: %s: %w", ErrUnavailable, spec.Label, c.Redactor.ScrubError(runErr))
}

// JSON runs name with args and decodes its standard output into v. A
// command that exits non-zero, or answers anything but JSON, is
// ErrUnavailable: a refused or garbled answer says nothing of what exists.
func (c CLI) JSON(ctx context.Context, v any, name string, args ...string) error {
	out, _, err := c.Run(ctx, name, args...)
	if err != nil {
		if errors.Is(err, ErrUnavailable) {
			return err
		}
		return fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if err := json.Unmarshal(out, v); err != nil {
		return fmt.Errorf("%w: %s answered malformed JSON", ErrUnavailable, c.label(name, args))
	}
	return nil
}

// label is name and the first argument: the tool and its service or verb.
func (c CLI) label(name string, args []string) string {
	if len(args) == 0 {
		return name
	}
	return name + " " + args[0]
}
