package fipsgate_test

import (
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/fipsgate"
)

var source = fipsgate.Source{Head: "head", Base: "base", Checkout: "merge", Tree: "tree", Run: "42", Attempt: 2}

const cryptoMode = fipsgate.CryptoModePrefix + "1.0.0"

func matrix() fipsgate.Matrix {
	return fipsgate.Matrix{Include: []fipsgate.Job{
		{Shard: "go-acceptance-packages", Timeout: 75},
		{Shard: "core", ParallelJobPartition: "core", Timeout: 75},
	}}
}

func children() map[string]string {
	return map[string]string{"fips-unit": "success", "fips-tests": "success"}
}

// receipts are passing receipts of unit, go-acceptance-packages and core on source's
// latest attempt.
func receipts() []fipsgate.Receipt {
	rows := make([]fipsgate.Receipt, 0, 3)
	for _, shard := range []string{"unit", "go-acceptance-packages", "core"} {
		s := source
		rows = append(rows, fipsgate.Receipt{
			Schema: 1, Shard: shard, Status: "success", Source: s, Seconds: 1, Scenarios: 3, Steps: 8, CryptoMode: cryptoMode,
		})
	}
	return rows
}

func TestUnitAPartialRerunOfTheSameSourceKeepsAnEarlierSuccess(t *testing.T) {
	rows := receipts()
	rows[0].Attempt = 1
	failed := rows[2]
	failed.Status, failed.Attempt = "failure", 1
	rows = append(rows, failed)
	s, err := fipsgate.Validate(matrix(), rows, children(), source, true, true)
	if err != nil || !s.Passed {
		t.Fatalf("Validate = %+v, %v", s, err)
	}
	attempts := make([]int, 0, len(s.Shards))
	for _, r := range s.Shards {
		attempts = append(attempts, r.Attempt)
	}
	if !slices.Equal(attempts, []int{2, 2, 1}) {
		t.Errorf("attempts %v, in shard order core, go-acceptance-packages, unit", attempts)
	}
}

func TestUnitEveryChildFailureCancellationSkipOrAbsenceRefusesTheGate(t *testing.T) {
	for child := range children() {
		for _, status := range []string{"failure", "cancelled", "skipped", ""} {
			c := children()
			if status == "" {
				delete(c, child)
			} else {
				c[child] = status
			}
			if _, err := fipsgate.Validate(matrix(), receipts(), c, source, true, true); !errors.Is(err, fipsgate.ErrGate) {
				t.Errorf("%s %q: %v", child, status, err)
			}
		}
	}
}

func TestUnitReceiptsCannotHideMissingFailedOrDuplicateWork(t *testing.T) {
	for name, change := range map[string]func([]fipsgate.Receipt) []fipsgate.Receipt{
		"missing":    func(rows []fipsgate.Receipt) []fipsgate.Receipt { return rows[:2] },
		"duplicate":  func(rows []fipsgate.Receipt) []fipsgate.Receipt { return append(rows, rows[2]) },
		"unexpected": func(rows []fipsgate.Receipt) []fipsgate.Receipt { rows[2].Shard = "unreviewed"; return rows },
		"failed":     earlierSuccess("failure"),
		"cancelled":  earlierSuccess("cancelled"),
		"skipped":    earlierSuccess("skipped"),
		"future":     func(rows []fipsgate.Receipt) []fipsgate.Receipt { rows[2].Attempt = 3; return rows },
		"no attempt": func(rows []fipsgate.Receipt) []fipsgate.Receipt { rows[2].Attempt = 0; return rows },
		"source":     func(rows []fipsgate.Receipt) []fipsgate.Receipt { rows[2].Checkout = "other"; return rows },
		"tree":       func(rows []fipsgate.Receipt) []fipsgate.Receipt { rows[2].Tree = "other"; return rows },
		"run":        func(rows []fipsgate.Receipt) []fipsgate.Receipt { rows[2].Run = "other"; return rows },
		"head":       func(rows []fipsgate.Receipt) []fipsgate.Receipt { rows[2].Head = "other"; return rows },
		"base":       func(rows []fipsgate.Receipt) []fipsgate.Receipt { rows[2].Base = "other"; return rows },
		"mode": func(rows []fipsgate.Receipt) []fipsgate.Receipt {
			rows[1].CryptoMode = "FIPS 140-3 mode off"
			return rows
		},
		"empty":    func(rows []fipsgate.Receipt) []fipsgate.Receipt { rows[2].Scenarios = 0; return rows },
		"no steps": func(rows []fipsgate.Receipt) []fipsgate.Receipt { rows[2].Steps = 0; return rows },
		"schema":   func(rows []fipsgate.Receipt) []fipsgate.Receipt { rows[2].Schema = 2; return rows },
		"seconds":  func(rows []fipsgate.Receipt) []fipsgate.Receipt { rows[2].Seconds = -1; return rows },
	} {
		if _, err := fipsgate.Validate(matrix(), change(receipts()), children(), source, true, true); !errors.Is(err, fipsgate.ErrGate) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// earlierSuccess makes core's latest attempt end with status after an
// earlier attempt passed.
func earlierSuccess(status string) func([]fipsgate.Receipt) []fipsgate.Receipt {
	return func(rows []fipsgate.Receipt) []fipsgate.Receipt {
		earlier := rows[2]
		earlier.Attempt = 1
		rows[2].Status = status
		return append(rows, earlier)
	}
}

func TestUnitTheMatrixCannotDuplicateOrSilentlyReselectWork(t *testing.T) {
	for name, change := range map[string]func(*fipsgate.Matrix){
		"duplicate":                      func(m *fipsgate.Matrix) { m.Include = append(m.Include, m.Include[1]) },
		"missing go-acceptance-packages": func(m *fipsgate.Matrix) { m.Include = m.Include[1:] },
		"two go-acceptance-packages":     func(m *fipsgate.Matrix) { m.Include = append(m.Include, m.Include[0]) },
		"unit":                           func(m *fipsgate.Matrix) { m.Include[1].Shard = "unit" },
		"no shard":                       func(m *fipsgate.Matrix) { m.Include[1].Shard, m.Include[1].ParallelJobPartition = "", "" },
		"selector":                       func(m *fipsgate.Matrix) { m.Include[1].ParallelJobPartition = "" },
		"go-acceptance-packages's":       func(m *fipsgate.Matrix) { m.Include[0].ParallelJobPartition = "core" },
		"budget":                         func(m *fipsgate.Matrix) { m.Include[1].Timeout = 60 },
		"over budget":                    func(m *fipsgate.Matrix) { m.Include[1].Timeout = 91 },
	} {
		m := matrix()
		change(&m)
		if _, err := fipsgate.Catalogue(m, true, true); !errors.Is(err, fipsgate.ErrGate) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got, err := fipsgate.Catalogue(matrix(), true, true); err != nil || !slices.Equal(got, []string{"core", "go-acceptance-packages", "unit"}) {
		t.Errorf("Catalogue = %v, %v", got, err)
	}
}

func TestUnitASelectionRequiresExactlyTheSelectedShards(t *testing.T) {
	core := fipsgate.Matrix{Include: []fipsgate.Job{matrix().Include[1]}}
	rows := []fipsgate.Receipt{receipts()[2]}
	kids := map[string]string{"test-selection": "success", "fips-unit": "skipped", "fips-tests": "success"}
	s, err := fipsgate.Validate(core, rows, kids, source, false, false)
	if err != nil || len(s.Shards) != 1 || s.Shards[0].Shard != "core" {
		t.Fatalf("Validate = %+v, %v", s, err)
	}
	for name, change := range map[string]func(map[string]string, []fipsgate.Receipt) []fipsgate.Receipt{
		"unit ran": func(k map[string]string, r []fipsgate.Receipt) []fipsgate.Receipt {
			k["fips-unit"] = "success"
			return r
		},
		"tests skipped": func(k map[string]string, r []fipsgate.Receipt) []fipsgate.Receipt {
			k["fips-tests"] = "skipped"
			return r
		},
		"extra":   func(_ map[string]string, r []fipsgate.Receipt) []fipsgate.Receipt { return append(r, receipts()[1]) },
		"missing": func(map[string]string, []fipsgate.Receipt) []fipsgate.Receipt { return nil },
	} {
		k := maps.Clone(kids)
		if _, err := fipsgate.Validate(core, change(k, slices.Clone(rows)), k, source, false, false); !errors.Is(err, fipsgate.ErrGate) {
			t.Errorf("%s: %v", name, err)
		}
	}
	nothing, err := fipsgate.Validate(fipsgate.Matrix{}, nil, map[string]string{"fips-unit": "skipped", "fips-tests": "skipped"}, source, false, false)
	if err != nil || len(nothing.Shards) != 0 || !nothing.Passed {
		t.Errorf("an empty selection = %+v, %v", nothing, err)
	}
	if _, err := fipsgate.Catalogue(core, true, true); !errors.Is(err, fipsgate.ErrGate) {
		t.Errorf("a run that selects everything without go-acceptance-packages: %v", err)
	}
}

// checkout is a checkout root with a start file three seconds before now.
func checkout(t *testing.T, now time.Time) (root, started string) {
	t.Helper()
	root = t.TempDir()
	started = filepath.Join(root, "started")
	if err := os.WriteFile(started, []byte(strconv.FormatInt(now.Unix()-3, 10)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return root, started
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestUnitAPartitionReceiptRequiresPassedStepsAndKeepsOnlyCounts(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	root, started := checkout(t, now)
	report := filepath.Join(root, "cover", "accept", "cucumber.json")
	for _, status := range []string{"passed", "failed", "skipped", "undefined", "pending"} {
		put(t, report, `[{"uri":"features/private.feature","elements":[{"type":"scenario","name":"private-input",`+
			`"steps":[{"result":{"status":"`+status+`"},"name":"private-secret"}]}]}]`)
		r, err := fipsgate.Record("core", "success", started, root, source, now)
		if status != "passed" {
			if !errors.Is(err, fipsgate.ErrGate) {
				t.Errorf("%s: %+v, %v", status, r, err)
			}
			continue
		}
		if err != nil || r.Scenarios != 1 || r.Steps != 1 || r.Seconds != 3 || r.Source != source {
			t.Fatalf("Record = %+v, %v", r, err)
		}
	}
	for name, content := range map[string]string{
		"no gherkin feature scenario":         "[]",
		"a stepless gherkin feature scenario": `[{"elements":[{"type":"scenario","steps":[]},{"type":"scenario","steps":[{"result":{"status":"passed"}}]}]}]`,
		"not a report":                        "{",
		"only a background":                   `[{"elements":[{"type":"background","steps":[{"result":{"status":"passed"}}]}]}]`,
	} {
		put(t, report, content)
		if _, err := fipsgate.Record("core", "success", started, root, source, now); !errors.Is(err, fipsgate.ErrGate) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if r, err := fipsgate.Record("core", "failure", started, root, source, now); err != nil || r.Status != "failure" || r.Scenarios != 0 {
		t.Errorf("a failed shard records %+v, %v", r, err)
	}
}

func TestUnitANativeReceiptRequiresTheCertifiedCryptoMode(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	root, started := checkout(t, now)
	if _, err := fipsgate.Record("go-acceptance-packages", "success", started, root, source, now); !errors.Is(err, fipsgate.ErrGate) {
		t.Errorf("no crypto mode: %v", err)
	}
	mode := filepath.Join(root, "cover", "go-acceptance-packages", fipsgate.CryptoModeFile)
	put(t, mode, "FIPS 140-3 mode off\n")
	if _, err := fipsgate.Record("go-acceptance-packages", "success", started, root, source, now); !errors.Is(err, fipsgate.ErrGate) {
		t.Errorf("another crypto mode: %v", err)
	}
	put(t, mode, cryptoMode+"\n")
	if r, err := fipsgate.Record("go-acceptance-packages", "success", started, root, source, now); err != nil || r.CryptoMode != cryptoMode {
		t.Errorf("Record = %+v, %v", r, err)
	}
	if r, err := fipsgate.Record("unit", "success", started, root, source, now); err != nil || r.CryptoMode != "" || r.Scenarios != 0 {
		t.Errorf("unit records %+v, %v", r, err)
	}
}

func TestUnitAStartTimeItCannotReadFailsTheReceipt(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	root, started := checkout(t, now)
	if _, err := fipsgate.Record("unit", "success", filepath.Join(root, "absent"), root, source, now); !errors.Is(err, fipsgate.ErrGate) {
		t.Errorf("no start file: %v", err)
	}
	put(t, started, "yesterday")
	if _, err := fipsgate.Record("unit", "success", started, root, source, now); !errors.Is(err, fipsgate.ErrGate) {
		t.Errorf("no start time: %v", err)
	}
	put(t, started, strconv.FormatInt(now.Unix()+60, 10))
	if r, err := fipsgate.Record("unit", "success", started, root, source, now); err != nil || r.Seconds != 0 {
		t.Errorf("a start in the future records %+v, %v", r, err)
	}
}

func TestUnitAReceiptLackingAKeyOrOfAnotherTypeIsRefused(t *testing.T) {
	whole := `{"schema":1,"shard":"core","status":"success","head":"h","base":"","checkout":"c","tree":"t","run":"1","attempt":1,"seconds":2,"scenarios":1,"steps":1}`
	if r, err := fipsgate.DecodeReceipt([]byte(whole)); err != nil || r.Shard != "core" || r.Attempt != 1 || r.Steps != 1 {
		t.Fatalf("DecodeReceipt = %+v, %v", r, err)
	}
	for name, raw := range map[string]string{
		"no seconds":     strings.Replace(whole, `"seconds":2,`, ``, 1),
		"a text attempt": strings.Replace(whole, `"attempt":1`, `"attempt":"1"`, 1),
		"a bool schema":  strings.Replace(whole, `"schema":1`, `"schema":true`, 1),
		"a float":        strings.Replace(whole, `"seconds":2`, `"seconds":2.5`, 1),
		"not an object":  `[]`,
	} {
		if _, err := fipsgate.DecodeReceipt([]byte(raw)); !errors.Is(err, fipsgate.ErrGate) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnitIdentityNamesTheTestedSourceAndRun(t *testing.T) {
	env := map[string]string{"PR_HEAD": "head", "PR_BASE": "base", "GITHUB_RUN_ID": "42", "GITHUB_RUN_ATTEMPT": "2"}
	git := func(args ...string) (string, error) {
		return map[string]string{"HEAD": "merge\n", "HEAD^{tree}": "tree\n"}[args[len(args)-1]], nil
	}
	if s, err := fipsgate.Identity(func(k string) string { return env[k] }, git); err != nil || s != source {
		t.Fatalf("Identity = %+v, %v", s, err)
	}
	for _, unset := range []string{"PR_HEAD", "GITHUB_RUN_ID", "GITHUB_RUN_ATTEMPT"} {
		if _, err := fipsgate.Identity(func(k string) string {
			if k == unset {
				return ""
			}
			return env[k]
		}, git); !errors.Is(err, fipsgate.ErrGate) {
			t.Errorf("without %s: %v", unset, err)
		}
	}
	errGit := errors.New("not a repository")
	if _, err := fipsgate.Identity(func(k string) string { return env[k] }, func(...string) (string, error) { return "", errGit }); !errors.Is(err, errGit) {
		t.Errorf("git failing: %v", err)
	}
}
