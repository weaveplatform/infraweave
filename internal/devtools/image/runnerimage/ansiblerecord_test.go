package runnerimage

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// ansibleRecords is the package's testdata/ansible, relative to the module
// root, which internal/platform/testkit/repofiles resolves paths against.
const ansibleRecords = "internal/devtools/image/runnerimage/testdata/ansible/"

// ansibleRecord is testdata/ansible/<phase>.jsonl, the record a real run
// of the ansible image's contract wrote for phase.
func ansibleRecord(t *testing.T, phase string) []byte {
	t.Helper()
	raw, err := repofiles.Read(t, ansibleRecords+phase+".jsonl")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// records are a record's lines as objects.
func records(t *testing.T, raw []byte) []map[string]any {
	t.Helper()
	lines := bytes.Split(bytes.TrimSpace(raw), []byte("\n"))
	out := make([]map[string]any, 0, len(lines))
	for _, line := range lines {
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

// encode is records as JSONL.
func encode(t *testing.T, records []map[string]any) []byte {
	t.Helper()
	var buf bytes.Buffer
	for _, r := range records {
		line, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	return buf.Bytes()
}

// taskOf is the first task of records whose key is value.
func taskOf(t *testing.T, records []map[string]any, key, value string) map[string]any {
	t.Helper()
	for _, r := range records[:len(records)-1] {
		if r[key] == value {
			return r
		}
	}
	t.Fatalf("no task has %s %s", key, value)
	return nil
}

// stats is the recap of records.
func stats(records []map[string]any) map[string]any {
	s, _ := records[len(records)-1]["stats"].(map[string]any)
	return s
}

func TestUnitCheckAnsibleRecordAcceptsEachPhase(t *testing.T) {
	for _, phase := range Phases {
		raw := ansibleRecord(t, phase)
		if err := CheckAnsibleRecord(raw, phase); err != nil {
			t.Errorf("%s: %v", phase, err)
		}
		if err := CheckAnsibleRecord(bytes.TrimSuffix(raw, []byte("\n")), phase); err != nil {
			t.Errorf("%s without the final newline: %v", phase, err)
		}
	}
}

func TestUnitCheckAnsibleRecordRefusesEachViolation(t *testing.T) {
	for _, row := range []struct {
		name, phase string
		mutate      func(t *testing.T, records []map[string]any) []map[string]any
		want        string
	}{
		{"an extra task key", phaseApply, func(_ *testing.T, r []map[string]any) []map[string]any {
			r[0]["result"] = "secret"
			return r
		}, "task 1 has the keys action, checkMode, host, playbook, result, role, status, task"},
		{"a missing task key", phaseApply, func(_ *testing.T, r []map[string]any) []map[string]any {
			delete(r[0], "role")
			return r
		}, "task 1 has the keys action, checkMode, host, playbook, status, task"},
		{"checkMode true on apply", phaseApply, func(_ *testing.T, r []map[string]any) []map[string]any {
			r[0]["checkMode"] = true
			return r
		}, "task 1 (ansible.builtin.copy) has checkMode true; want false"},
		{"checkMode true for ansible.builtin.command on check", phaseCheck, func(t *testing.T, r []map[string]any) []map[string]any {
			taskOf(t, r, "action", commandAction)["checkMode"] = true
			return r
		}, "(ansible.builtin.command) has checkMode true; want false"},
		{"checkMode a string", phaseCheck, func(_ *testing.T, r []map[string]any) []map[string]any {
			r[0]["checkMode"] = "true"
			return r
		}, "task 1: json"},
		{"no rescued status", phaseApply, func(t *testing.T, r []map[string]any) []map[string]any {
			taskOf(t, r, "status", "rescued")["status"] = "ok"
			return r
		}, "no task is rescued"},
		{"a changed status on fail", phaseFail, func(_ *testing.T, r []map[string]any) []map[string]any {
			r[0]["status"] = "changed"
			return r
		}, "a changed task: true; want false"},
		{"no failed status on fail", phaseFail, func(t *testing.T, r []map[string]any) []map[string]any {
			taskOf(t, r, "status", "failed")["status"] = "ok"
			return r
		}, "a failed task: false; want true"},
		{"a failed status on apply", phaseApply, func(_ *testing.T, r []map[string]any) []map[string]any {
			r[len(r)-2]["status"] = "failed"
			return r
		}, "a failed task: true; want false"},
		{"an extra stats key", phaseApply, func(_ *testing.T, r []map[string]any) []map[string]any {
			stats(r)["unreachable"] = map[string]any{}
			return r
		}, "stats has the keys changed, dark, failures, ignored, ok, processed, rescued, skipped, unreachable"},
		{"rescued.localhost 2", phaseApply, func(_ *testing.T, r []map[string]any) []map[string]any {
			stats(r)["rescued"] = map[string]any{"localhost": 2}
			return r
		}, "stats rescued.localhost is 2; want 1"},
		{"no ignored.localhost", phaseCheck, func(_ *testing.T, r []map[string]any) []map[string]any {
			stats(r)["ignored"] = map[string]any{}
			return r
		}, "stats ignored.localhost is 0; want 1"},
		{"failures.localhost 1 on apply", phaseApply, func(_ *testing.T, r []map[string]any) []map[string]any {
			stats(r)["failures"] = map[string]any{"localhost": 1}
			return r
		}, "stats failures.localhost is 1; want 0"},
		{"no failures.localhost on fail", phaseFail, func(_ *testing.T, r []map[string]any) []map[string]any {
			stats(r)["failures"] = map[string]any{}
			return r
		}, "stats failures.localhost is 0; want 1"},
		{"a count that is no number", phaseApply, func(_ *testing.T, r []map[string]any) []map[string]any {
			stats(r)["ok"] = map[string]any{"localhost": "4"}
			return r
		}, "stats ok is no count per host"},
		{"a last record without stats", phaseApply, func(_ *testing.T, r []map[string]any) []map[string]any {
			return r[:len(r)-1]
		}, "the last record has no stats object"},
		{"a single record", phaseApply, func(_ *testing.T, r []map[string]any) []map[string]any {
			return r[len(r)-1:]
		}, "1 records; want the tasks, then the recap"},
	} {
		raw := encode(t, row.mutate(t, records(t, ansibleRecord(t, row.phase))))
		err := CheckAnsibleRecord(raw, row.phase)
		if !errors.Is(err, ErrRunnerImage) || !strings.Contains(err.Error(), "ansible record ("+row.phase+"): ") ||
			!strings.Contains(err.Error(), row.want) {
			t.Errorf("%s: %v; want %q", row.name, err, row.want)
		}
	}
	for name, raw := range map[string]string{
		"a non-JSON line":  "not json\n" + string(ansibleRecord(t, phaseApply)),
		"a line no object": "[1]\n" + string(ansibleRecord(t, phaseApply)),
		"a blank line":     "\n" + string(ansibleRecord(t, phaseApply)),
	} {
		if err := CheckAnsibleRecord([]byte(raw), phaseApply); err == nil || !strings.Contains(err.Error(), "line 1 is no JSON object") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnitCheckAnsibleRecordRefusesAnUnknownPhase(t *testing.T) {
	err := CheckAnsibleRecord(ansibleRecord(t, phaseApply), "destroy")
	wantError(t, "destroy", err, `"destroy" is none of the phases check, apply, fail`)
}
