package auth

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// SCIMComplianceDir is the directory under the suite's output that holds
// the tester's report: report.jsonl, one JSON object per check, and
// summary.txt, its counts and the seed that repeats the run.
const SCIMComplianceDir = "scim-protocol-compliance"

// scimDepartures are the checks the service provider fails on purpose,
// each group with its reason. Embedding them makes the file a source of
// this package, so a change to it selects what a change to the package
// selects.
//
//go:embed scim_departures.json
var scimDepartures []byte

// scimDeparturesFile is where scimDepartures live, for a failure to name.
const scimDeparturesFile = "test/acceptance/internal/steps/auth/scim_departures.json"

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

// compliance runs scim2-tester, through scim2-cli in a container of
// deps.ImageSCIM2CLI, against replica's /scim/v2 with the token tok, and
// fails when the tester reports no check, or a failed check that no
// departure of scimDepartures covers. The container reaches the replica at
// the loopback address the scenario reaches it on: Network puts it in the
// host's network on Linux and behind a forwarder elsewhere. The token
// reaches the tester through SCIM_CLI_HEADERS rather than its command
// line, which other users of the host can read.
//
// ref: decision 0016
func (s *scimSteps) compliance(ctx context.Context, replica, tok string) (err error) {
	token, ok := s.w.Tokens[tok]
	if !ok {
		return fmt.Errorf("%w: no token %q", harness.ErrStep, tok)
	}
	departures, err := readDepartures(scimDepartures)
	if err != nil {
		return err
	}
	base := s.w.Base(replica)
	u, err := url.Parse(base)
	if err != nil || u.Port() == "" {
		return fmt.Errorf("%w: replica %s's address %q names no port", harness.ErrStep, replica, base)
	}
	l, err := s.w.Suite.Launchers(ctx)
	if err != nil {
		return err
	}
	scenario := kernel.NewULID().String()
	defer func() {
		err = errors.Join(err, l.Remove(context.WithoutCancel(ctx), harness.LabelScenario, scenario))
	}()
	network, err := l.Network(ctx, scenario, u.Port())
	if err != nil {
		return err
	}
	dir := filepath.Join(s.w.Suite.Out, SCIMComplianceDir)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("the report directory: %w", err)
	}
	code, report, summary, err := l.RunOnce(ctx, harness.OneShot{
		Scenario: scenario, Network: network, Image: deps.ImageSCIM2CLI,
		Env:  []string{"SCIM_CLI_HEADERS=Authorization: Bearer " + token},
		Args: []string{"--url", base + "/scim/v2", "test", "--format", "jsonl"},
	})
	if err != nil {
		return fmt.Errorf("%w: scim2-tester did not run: %w", harness.ErrStep, err)
	}
	if err := errors.Join(
		os.WriteFile(filepath.Join(dir, "report.jsonl"), []byte(report), 0o600),
		os.WriteFile(filepath.Join(dir, "summary.txt"), []byte(summary), 0o600),
	); err != nil {
		return fmt.Errorf("write the report: %w", err)
	}
	fmt.Printf("acceptance: scim2-tester's report is in %s\n%s", dir, summary)
	// scim2-cli exits 1 when a check fails, which a departure may cover;
	// any other exit is the step's failure.
	if code != 0 && code != 1 {
		return fmt.Errorf("%w: scim2-tester exited %d\n%s", harness.ErrStep, code, summary)
	}
	return judge([]byte(report), departures)
}

// readDepartures decodes the departures file's bytes raw, refusing a
// member it does not know.
func readDepartures(raw []byte) ([]scimDeparture, error) {
	var file struct {
		Departures []scimDeparture `json:"departures"`
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&file); err != nil {
		return nil, fmt.Errorf("%w: the SCIM departures: %w", harness.ErrStep, err)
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
			len(unrecorded), scimDeparturesFile, strings.Join(unrecorded, "\n"))
	}
	return nil
}
