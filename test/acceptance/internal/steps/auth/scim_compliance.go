package auth

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// EnvSCIMTester names the scim2-cli executable the compliance step runs;
// unset, the step looks for scim2 on PATH.
const EnvSCIMTester = "INFRAWEAVE_ACCEPT_SCIM_TESTER"

// SCIMComplianceDir is the directory under the suite's output that holds
// the tester's report: report.jsonl, one JSON object per check, and
// summary.txt, its counts and the seed that repeats the run.
const SCIMComplianceDir = "scim-compliance"

// scimDepartures is the file, under the repository root, of the checks
// the service provider fails on purpose, each group with its reason.
const scimDepartures = "test/scim-compliance/departures.json"

// scimCheck is one line of the tester's JSON Lines report.
type scimCheck struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	ResourceType string `json:"resource_type"` //nolint:tagliatelle // scim2-cli's field
	Attribute    string `json:"attribute"`
	Outcome      string `json:"outcome"`
	Reason       string `json:"reason"`
}

// scimDeparture is a group of checks the service provider fails on
// purpose: each of checks on resourceType for each of attributes.
type scimDeparture struct {
	Name         string   `json:"name"`
	Reason       string   `json:"reason"`
	ResourceType string   `json:"resourceType"`
	Checks       []string `json:"checks"`
	Attributes   []string `json:"attributes"`
}

func (d scimDeparture) covers(c scimCheck) bool {
	return c.ResourceType == d.ResourceType && slices.Contains(d.Checks, c.Title) &&
		slices.Contains(d.Attributes, c.Attribute)
}

// compliance runs scim2-tester, through scim2-cli, against replica's
// /scim/v2 with the token tok, and fails when the tester reports no
// check, or a failed check that no departure of scimDepartures covers.
// The token reaches the tester through SCIM_CLI_HEADERS rather than its
// command line, which other users of the host can read.
//
// ref: decision 0016
func (s *scimSteps) compliance(ctx context.Context, replica, tok string) error {
	token, ok := s.w.Tokens[tok]
	if !ok {
		return fmt.Errorf("%w: no token %q", harness.ErrStep, tok)
	}
	departures, err := readDepartures(s.w.Suite.T, scimDepartures)
	if err != nil {
		return err
	}
	tester := os.Getenv(EnvSCIMTester)
	if tester == "" {
		tester = "scim2"
	}
	path, err := exec.LookPath(tester)
	if err != nil {
		return fmt.Errorf("%w: scim2-cli is not installed (set %s): %w", harness.ErrStep, EnvSCIMTester, err)
	}
	dir := filepath.Join(s.w.Suite.Out, SCIMComplianceDir)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("the report directory: %w", err)
	}
	var report, summary bytes.Buffer
	cmd := exec.CommandContext(ctx, path, "--url", s.w.Base(replica)+"/scim/v2", "test", "--format", "jsonl")
	cmd.Env = append(os.Environ(), "SCIM_CLI_HEADERS=Authorization: Bearer "+token)
	cmd.Stdout, cmd.Stderr = &report, &summary
	runErr := cmd.Run()
	if err := errors.Join(
		os.WriteFile(filepath.Join(dir, "report.jsonl"), report.Bytes(), 0o600),
		os.WriteFile(filepath.Join(dir, "summary.txt"), summary.Bytes(), 0o600),
	); err != nil {
		return fmt.Errorf("write the report: %w", err)
	}
	fmt.Printf("acceptance: scim2-tester's report is in %s\n%s", dir, summary.String())
	// scim2-cli exits 1 when a check fails, which a departure may cover;
	// any other failure to run is the step's.
	if exit, ok := errors.AsType[*exec.ExitError](runErr); runErr != nil && (!ok || exit.ExitCode() != 1) {
		return fmt.Errorf("%w: scim2-tester did not run: %w\n%s", harness.ErrStep, runErr, summary.String())
	}
	return judge(report.Bytes(), departures)
}

// readDepartures reads the departures file at path, refusing a member it
// does not know.
func readDepartures(tb testing.TB, path string) ([]scimDeparture, error) {
	tb.Helper()
	raw, err := repofiles.Read(tb, path)
	if err != nil {
		return nil, fmt.Errorf("%w: the SCIM departures: %w", harness.ErrStep, err)
	}
	var file struct {
		Departures []scimDeparture `json:"departures"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil {
		return nil, fmt.Errorf("%w: the SCIM departures %s: %w", harness.ErrStep, path, err)
	}
	return file.Departures, nil
}

// judge fails a report of no check, or with a failed check no departure
// covers, naming each.
func judge(report []byte, departures []scimDeparture) error {
	var checks, departed int
	var unrecorded []string
	lines := bufio.NewScanner(bytes.NewReader(report))
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var c scimCheck
		if err := json.Unmarshal(lines.Bytes(), &c); err != nil {
			return fmt.Errorf("%w: a report line: %w: %s", harness.ErrStep, err, lines.Bytes())
		}
		checks++
		if c.Outcome != "FAILED" {
			continue
		}
		if slices.ContainsFunc(departures, func(d scimDeparture) bool { return d.covers(c) }) {
			departed++
			continue
		}
		unrecorded = append(unrecorded, c.ID+": "+c.Reason)
	}
	if err := lines.Err(); err != nil {
		return fmt.Errorf("%w: the report: %w", harness.ErrStep, err)
	}
	fmt.Printf("acceptance: scim2-tester ran %d checks; %d failed as recorded departures\n", checks, departed)
	switch {
	case checks == 0:
		return fmt.Errorf("%w: scim2-tester reported no check", harness.ErrStep)
	case len(unrecorded) > 0:
		return fmt.Errorf("%w: %d failed checks are not recorded departures (%s):\n%s", harness.ErrStep,
			len(unrecorded), scimDepartures, strings.Join(unrecorded, "\n"))
	}
	return nil
}
