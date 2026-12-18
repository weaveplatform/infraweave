package fipsgate

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
)

// ErrGate is returned for a receipt that cannot be recorded and for a set
// of receipts that does not prove every selected shard passed.
var ErrGate = errors.New("certified FIPS")

// Shards the gate names apart from the matrix's parallel job partitions.
const (
	// Unit is the shard of the fips-unit job, which no matrix lists.
	Unit = "unit"
	// GoAcceptancePackages is the matrix's shard of the go-acceptance-packages
	// capability profile.
	GoAcceptancePackages = "go-acceptance-packages"
)

// CryptoModePrefix starts the crypto mode go-acceptance-packages' application
// reports under fips140=only.
const CryptoModePrefix = "FIPS 140-3 mode only, Go Cryptographic Module v"

// CryptoModeFile is the file below cover/go-acceptance-packages that
// go-acceptance-packages writes the application's crypto mode to.
const CryptoModeFile = "runtime-crypto-mode.txt"

// The budget of a FIPS shard, in minutes. It exceeds the sixty-minute
// package deadline infraweave-lab gives a capability profile run, so the
// deadline, which names the running test, fires first.
const (
	minTimeout = 60
	maxTimeout = 90
)

// Source is the tested source and run a receipt describes.
type Source struct {
	// Head and Base are the pull request's head and base commits.
	Head string `json:"head"`
	Base string `json:"base"`
	// Checkout and Tree are the checked-out commit and its tree.
	Checkout string `json:"checkout"`
	Tree     string `json:"tree"`
	// Run and Attempt are the workflow run's ID and attempt.
	Run     string `json:"run"`
	Attempt int    `json:"attempt"`
}

// Receipt is result.json: one shard's bounded execution facts. It holds
// counts and the crypto mode, never a gherkin feature scenario's name or
// text.
type Receipt struct {
	Schema int    `json:"schema"`
	Shard  string `json:"shard"`
	Status string `json:"status"`
	Source
	Seconds    int    `json:"seconds"`
	Scenarios  int    `json:"scenarios,omitempty"`
	Steps      int    `json:"steps,omitempty"`
	CryptoMode string `json:"cryptoMode,omitempty"`
}

// required are the keys every receipt carries.
var required = []string{"schema", "shard", "status", "head", "base", "checkout", "tree", "run", "attempt", "seconds"}

// DecodeReceipt reads a receipt, refusing one that lacks a key or holds a
// value of another type.
func DecodeReceipt(raw []byte) (Receipt, error) {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(raw, &keys); err != nil {
		return Receipt{}, fmt.Errorf("%w: invalid FIPS receipt: %w", ErrGate, err)
	}
	for _, k := range required {
		if _, ok := keys[k]; !ok {
			return Receipt{}, fmt.Errorf("%w: invalid FIPS receipt: no %s", ErrGate, k)
		}
	}
	var r Receipt
	if err := json.Unmarshal(raw, &r); err != nil {
		return Receipt{}, fmt.Errorf("%w: invalid FIPS receipt: %w", ErrGate, err)
	}
	return r, nil
}

// Job is one entry of the FIPS matrix infraweave-lab matrix parallel-job-partitions --fips prints.
type Job struct {
	Shard                string `json:"shard"`
	ParallelJobPartition string `json:"parallelJobPartition,omitempty"`
	// Timeout is the shard's budget in minutes.
	Timeout int `json:"timeout"`
}

// Matrix is the FIPS matrix.
type Matrix struct {
	Include []Job `json:"include"`
}

// Catalogue returns the shards a run must pass: the matrix's, and unit
// when the test selection selected unit packages. A pull request's test selection may select
// no unit package, no Go acceptance package and no parallel job partition;
// a run that selects everything needs unit and go-acceptance-packages. It
// refuses a matrix that lists a shard twice, lists unit, or gives a shard
// another parallel job partition or a budget
// outside (60, 90] minutes.
func Catalogue(m Matrix, unit, everything bool) ([]string, error) {
	names := make([]string, 0, len(m.Include)+1)
	natives := 0
	for _, j := range m.Include {
		if j.Shard == "" || j.Shard == Unit || slices.Contains(names, j.Shard) {
			return nil, fmt.Errorf("%w: duplicate FIPS matrix shard", ErrGate)
		}
		names = append(names, j.Shard)
		if j.Shard == GoAcceptancePackages {
			natives++
		}
	}
	if everything && (!unit || natives != 1) {
		return nil, fmt.Errorf("%w: incomplete FIPS matrix for a run that selects everything", ErrGate)
	}
	for _, j := range m.Include {
		want := j.Shard
		if j.Shard == GoAcceptancePackages {
			want = ""
		}
		if j.ParallelJobPartition != want || j.Timeout <= minTimeout || j.Timeout > maxTimeout {
			return nil, fmt.Errorf("%w: invalid FIPS shard selector or budget", ErrGate)
		}
	}
	if unit {
		names = append(names, Unit)
	}
	slices.Sort(names)
	return names, nil
}

// Record returns the receipt of shard, which ended with status, a job
// step outcome such as success or failure, in the checkout at root. The
// started file holds the Unix time the shard began. A successful
// parallel job partition shard must have run at least one
// gherkin feature scenario and step, with every step passed, by its
// cucumber report under cover/accept; a successful
// go-acceptance-packages shard must have recorded the certified crypto
// mode under cover/go-acceptance-packages.
func Record(shard, status, started, root string, src Source, now time.Time) (Receipt, error) {
	raw, err := os.ReadFile(started) //nolint:gosec // the job's own start time
	if err != nil {
		return Receipt{}, fmt.Errorf("%w: the start time: %w", ErrGate, err)
	}
	begun, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil {
		return Receipt{}, fmt.Errorf("%w: the start time in %s: %w", ErrGate, started, err)
	}
	r := Receipt{Schema: 1, Shard: shard, Status: status, Source: src, Seconds: int(max(0, now.Unix()-begun))}
	if status != "success" {
		return r, nil
	}
	switch shard {
	case Unit:
	case GoAcceptancePackages:
		mode, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(acceptancerun.CoverNative), CryptoModeFile)) //nolint:gosec // go-acceptance-packages' own record
		if err != nil || !strings.HasPrefix(strings.TrimSpace(string(mode)), CryptoModePrefix) {
			return Receipt{}, fmt.Errorf("%w: go-acceptance-packages did not verify the application's crypto mode", ErrGate)
		}
		r.CryptoMode = strings.TrimSpace(string(mode))
	default:
		c, err := acceptancerun.ReadCensus(filepath.Join(root, filepath.FromSlash(acceptancerun.CoverAccept), acceptancerun.CucumberFile))
		if err != nil || c.Scenarios == 0 || c.Steps == 0 || c.Empty > 0 || c.Passed != c.Steps {
			return Receipt{}, fmt.Errorf("%w: the parallel job partition did not pass nonempty gherkin feature scenarios and every step", ErrGate)
		}
		r.Scenarios, r.Steps = c.Scenarios, c.Steps
	}
	return r, nil
}

// Summary is summary.json: the receipts the gate accepted, one per shard.
type Summary struct {
	Passed bool      `json:"passed"`
	Source Source    `json:"source"`
	Shards []Receipt `json:"shards"`
}

// Validate requires the receipts to prove that every shard Catalogue names
// passed on src. children maps each job the gate needs to its result:
// fips-unit must have succeeded when unit packages were selected and been
// skipped otherwise, and fips-tests the same for a nonempty matrix. Each
// receipt must name a catalogued shard, an attempt of src's run up to its
// own and src's source, once per shard and attempt; the greatest attempt
// of each shard decides it, so a partial rerun keeps an earlier attempt's
// success. That attempt must have succeeded, with the crypto mode for
// go-acceptance-packages and a nonempty census for a
// parallel job partition.
func Validate(m Matrix, receipts []Receipt, children map[string]string, src Source, unit, everything bool) (Summary, error) {
	expected, err := Catalogue(m, unit, everything)
	if err != nil {
		return Summary{}, err
	}
	want := map[string]string{"fips-unit": "skipped", "fips-tests": "skipped"}
	if unit {
		want["fips-unit"] = "success"
	}
	if len(m.Include) > 0 {
		want["fips-tests"] = "success"
	}
	for name, result := range want {
		if children[name] != result {
			return Summary{}, fmt.Errorf("%w: a required FIPS job failed, was cancelled, skipped or missing", ErrGate)
		}
	}
	selected := map[string]Receipt{}
	type attempt struct {
		shard string
		n     int
	}
	seen := map[attempt]bool{}
	for _, r := range receipts {
		if !slices.Contains(expected, r.Shard) || r.Attempt < 1 || r.Attempt > src.Attempt {
			return Summary{}, fmt.Errorf("%w: unexpected FIPS shard or run attempt", ErrGate)
		}
		if seen[attempt{r.Shard, r.Attempt}] {
			return Summary{}, fmt.Errorf("%w: duplicate FIPS shard receipt for one attempt", ErrGate)
		}
		seen[attempt{r.Shard, r.Attempt}] = true
		if r.Head != src.Head || r.Base != src.Base || r.Checkout != src.Checkout || r.Tree != src.Tree || r.Run != src.Run {
			return Summary{}, fmt.Errorf("%w: FIPS receipts do not describe the same tested source and run", ErrGate)
		}
		if r.Schema != 1 || r.Seconds < 0 {
			return Summary{}, fmt.Errorf("%w: invalid FIPS receipt", ErrGate)
		}
		if prior, ok := selected[r.Shard]; !ok || r.Attempt > prior.Attempt {
			selected[r.Shard] = r
		}
	}
	if len(selected) != len(expected) {
		return Summary{}, fmt.Errorf("%w: missing FIPS shard receipts", ErrGate)
	}
	s := Summary{Passed: true, Source: src, Shards: make([]Receipt, 0, len(expected))}
	for _, name := range expected {
		r := selected[name]
		if r.Status != "success" {
			return Summary{}, fmt.Errorf("%w: the latest execution of shard %s did not succeed", ErrGate, name)
		}
		switch {
		case name == GoAcceptancePackages && !strings.HasPrefix(r.CryptoMode, CryptoModePrefix):
			return Summary{}, fmt.Errorf("%w: missing go-acceptance-packages' crypto proof", ErrGate)
		case name != GoAcceptancePackages && name != Unit && (r.Scenarios <= 0 || r.Steps <= 0):
			return Summary{}, fmt.Errorf("%w: missing shard %s's gherkin feature scenario execution proof", ErrGate, name)
		}
		s.Shards = append(s.Shards, r)
	}
	return s, nil
}

// Identity returns the source a job tested: the pull request's head from
// PR_HEAD, its base from PR_BASE, which a push leaves empty, the run from
// GITHUB_RUN_ID and GITHUB_RUN_ATTEMPT, and the checkout's commit and tree
// from git.
func Identity(getenv func(string) string, git func(args ...string) (string, error)) (Source, error) {
	s := Source{Head: getenv("PR_HEAD"), Base: getenv("PR_BASE"), Run: getenv("GITHUB_RUN_ID")}
	if s.Head == "" || s.Run == "" {
		return Source{}, fmt.Errorf("%w: PR_HEAD and GITHUB_RUN_ID name the tested source and run, and one is unset", ErrGate)
	}
	n, err := strconv.Atoi(getenv("GITHUB_RUN_ATTEMPT"))
	if err != nil || n < 1 {
		return Source{}, fmt.Errorf("%w: GITHUB_RUN_ATTEMPT is no run attempt", ErrGate)
	}
	s.Attempt = n
	for _, f := range []struct {
		to  *string
		rev string
	}{{&s.Checkout, "HEAD"}, {&s.Tree, "HEAD^{tree}"}} {
		out, err := git("rev-parse", f.rev)
		if err != nil {
			return Source{}, fmt.Errorf("%w: git rev-parse %s: %w", ErrGate, f.rev, err)
		}
		*f.to = strings.TrimSpace(out)
	}
	return s, nil
}

// marshal renders value as indented JSON with a final newline.
func marshal(value any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetIndent("", "  ")
	if err := e.Encode(value); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrGate, err)
	}
	return b.Bytes(), nil
}
