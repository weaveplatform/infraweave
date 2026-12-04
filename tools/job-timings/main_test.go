package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestUnitTimingsRenderJobEvidence(t *testing.T) {
	const jobs = `[{"name":"lab|suite","conclusion":"skipped","created_at":"2026-12-03T10:00:10Z"},
	{"name":"unit","conclusion":"success","created_at":"2026-12-03T10:00:00Z","started_at":"2026-12-03T10:00:12Z","completed_at":"2026-12-03T10:03:27Z"},
	{"name":"timings","status":"in_progress","created_at":"2026-12-03T10:03:29Z","started_at":"2026-12-03T10:03:30Z"}]`
	for _, input := range []string{jobs, `{"jobs":` + jobs + `}`, `[{"jobs":` + jobs + `},{"jobs":[]}]`} {
		var out bytes.Buffer
		if err := run([]string{"-"}, strings.NewReader(input), &out); err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{
			"| unit | success | 12s | 3m 15s |",
			"| lab\\|suite | skipped | – | – |",
			"| timings | in_progress | 1s | – |",
			"2 of 3 jobs took a runner; the longest wait was 12s, and the finished jobs ran for 3m 15s in all.",
		} {
			if !strings.Contains(out.String(), want) {
				t.Errorf("missing %s in %s", want, out.String())
			}
		}
	}
	var out bytes.Buffer
	if err := timings(strings.NewReader("[]"), &out); err != nil || !strings.Contains(out.String(), "0 of 0 jobs took a runner") {
		t.Fatalf("empty summary = %s, %v", out.String(), err)
	}
}
