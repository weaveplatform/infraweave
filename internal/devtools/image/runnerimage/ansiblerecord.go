package runnerimage

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// The phases of deploy/images/tests/ansible.yml that ansible.sh runs:
// --check, a plain apply, and an apply with terminal_failure set.
const (
	phaseCheck = "check"
	phaseApply = "apply"
	phaseFail  = "fail"
)

// Phases are the phases whose records Contract checks, in the order
// ansible.sh runs them.
var Phases = []string{phaseCheck, phaseApply, phaseFail}

// commandAction is the one module the playbook runs that ignores check
// mode, so its tasks record checkMode false even under --check.
const commandAction = "ansible.builtin.command"

// recordHost is the one host the playbook runs on.
const recordHost = "localhost"

// The keys the infraweave callback writes: each task's metadata, never
// its result, and the recap's counters.
var (
	taskKeys  = []string{"action", "checkMode", "host", "playbook", "role", "status", "task"}
	statsKeys = []string{"changed", "dark", "failures", "ignored", "ok", "processed", "rescued", "skipped"}
	// Statuses the playbook produces in every phase: it skips a task,
	// ignores one failure and rescues another.
	everyPhase = []string{"ok", "skipped", "ignored", "rescued"}
)

// CheckAnsibleRecord checks the JSONL record the infraweave callback
// wrote for one phase of deploy/images/tests/ansible.yml: check, apply or
// fail.
func CheckAnsibleRecord(record []byte, phase string) error {
	if !slices.Contains(Phases, phase) {
		return fmt.Errorf("%w: ansible record: %q is none of the phases %s", ErrRunnerImage, phase, strings.Join(Phases, ", "))
	}
	refuse := func(format string, args ...any) error {
		return fmt.Errorf("%w: ansible record (%s): %s", ErrRunnerImage, phase, fmt.Sprintf(format, args...))
	}
	lines := bytes.Split(bytes.TrimSuffix(record, []byte("\n")), []byte("\n"))
	records := make([]map[string]json.RawMessage, len(lines))
	for i, line := range lines {
		if err := json.Unmarshal(line, &records[i]); err != nil || records[i] == nil {
			return refuse("line %d is no JSON object: %s", i+1, line)
		}
	}
	if len(records) < 2 {
		return refuse("%d records; want the tasks, then the recap", len(records))
	}
	tasks, last := records[:len(records)-1], records[len(records)-1]
	var stats map[string]json.RawMessage
	if err := json.Unmarshal(last["stats"], &stats); err != nil || stats == nil {
		return refuse("the last record has no stats object")
	}
	statuses := map[string]bool{}
	for i, raw := range tasks {
		if keys := slices.Sorted(maps.Keys(raw)); !slices.Equal(keys, taskKeys) {
			return refuse("task %d has the keys %s; want %s", i+1, strings.Join(keys, ", "), strings.Join(taskKeys, ", "))
		}
		var task struct {
			Action    string `json:"action"`
			Status    string `json:"status"`
			CheckMode bool   `json:"checkMode"`
		}
		if err := json.Unmarshal(lines[i], &task); err != nil {
			return refuse("task %d: %v", i+1, err)
		}
		if want := phase == phaseCheck && task.Action != commandAction; task.CheckMode != want {
			return refuse("task %d (%s) has checkMode %t; want %t", i+1, task.Action, task.CheckMode, want)
		}
		statuses[task.Status] = true
	}
	for _, status := range everyPhase {
		if !statuses[status] {
			return refuse("no task is %s", status)
		}
	}
	if statuses["changed"] != (phase != phaseFail) {
		return refuse("a changed task: %t; want %t", statuses["changed"], phase != phaseFail)
	}
	if statuses["failed"] != (phase == phaseFail) {
		return refuse("a failed task: %t; want %t", statuses["failed"], phase == phaseFail)
	}
	return checkRecap(stats, phase, refuse)
}

// checkRecap checks the recap's counters: one rescued and one ignored
// failure on the host, and one failure in the fail phase only.
func checkRecap(stats map[string]json.RawMessage, phase string, refuse func(string, ...any) error) error {
	if keys := slices.Sorted(maps.Keys(stats)); !slices.Equal(keys, statsKeys) {
		return refuse("stats has the keys %s; want %s", strings.Join(keys, ", "), strings.Join(statsKeys, ", "))
	}
	counts := map[string]map[string]int{}
	for key, raw := range stats {
		var byHost map[string]int
		if err := json.Unmarshal(raw, &byHost); err != nil {
			return refuse("stats %s is no count per host: %s", key, raw)
		}
		counts[key] = byHost
	}
	for _, key := range []string{"rescued", "ignored"} {
		if n, ok := counts[key][recordHost]; !ok || n != 1 {
			return refuse("stats %s.%s is %d; want 1", key, recordHost, n)
		}
	}
	want := 0
	if phase == phaseFail {
		want = 1
	}
	if n := counts["failures"][recordHost]; n != want {
		return refuse("stats failures.%s is %d; want %d", recordHost, n, want)
	}
	return nil
}
