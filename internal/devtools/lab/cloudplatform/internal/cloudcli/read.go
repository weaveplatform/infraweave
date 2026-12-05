package cloudcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// Preflight results shared by the providers. They carry no private values.
var (
	ErrReply   = errors.New("provider CLI could not verify the request")
	ErrAccount = errors.New("the provider identity does not match the explicit inputs")
	ErrQuota   = errors.New("regional vCPU quota is missing or below the suite bound")
	ErrCluster = errors.New("the existing cluster did not match the inputs or was not ready")
)

var ambiguousMissing = regexp.MustCompile(`(?i)(permission.denied|not authorized|(?:or|which)\b[^\n]*\b(?:permission|access))`)

// Read runs one read-only cloud CLI command and decodes its JSON response.
func Read(ctx context.Context, runner command.Runner, executable string, out any, args ...string) error {
	_, err := request(ctx, runner, executable, nil, out, args)
	return err
}

// Probe returns false only when the CLI reports a provider-specific missing
// resource response. CLI output and arguments stay out of errors.
func Probe(ctx context.Context, runner command.Runner, executable string, missing *regexp.Regexp, out any, args ...string) (bool, error) {
	return request(ctx, runner, executable, missing, out, args)
}

func request(ctx context.Context, runner command.Runner, executable string, missing *regexp.Regexp, out any, args []string) (bool, error) {
	if runner == nil {
		runner = command.Exec{}
	}
	var stdout, stderr bytes.Buffer
	spec := command.Spec{Path: executable, Args: args, Stdout: &stdout, Bound: time.Minute}
	if missing != nil {
		spec.Stderr = &stderr
	}
	err := command.Run(ctx, runner, spec)
	if err != nil {
		if ctx.Err() != nil {
			return false, fmt.Errorf("%s %s: %w", executable, args[0], context.Cause(ctx))
		}
		if missing != nil && errors.Is(err, command.ErrExit) && missing.Match(stderr.Bytes()) && !ambiguousMissing.Match(stderr.Bytes()) {
			return false, nil
		}
		return false, fmt.Errorf("%s %s: %w", executable, args[0], ErrReply)
	}
	if json.Unmarshal(stdout.Bytes(), out) != nil {
		return false, fmt.Errorf("%s %s returned malformed JSON: %w", executable, args[0], ErrReply)
	}
	return true, nil
}
