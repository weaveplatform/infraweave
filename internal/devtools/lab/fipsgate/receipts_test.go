package fipsgate

import (
	"encoding/json"
	"strings"
	"testing"
)

const fullMatrix = `{"include":[{"shard":"native","partition":"","timeout":75},{"shard":"core","partition":"core","timeout":75}]}`

func testMatrix(t *testing.T, data string) matrix {
	t.Helper()
	var result matrix
	if err := json.Unmarshal([]byte(data), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestUnitFIPSValidatesJobOutcomesAndLatestAttempts(t *testing.T) {
	src := source{Head: "head", Base: "base", Checkout: "checkout", Tree: "tree", Run: "run", Attempt: 2}
	seconds := int64(13)
	outcomes := func() map[string]child { return map[string]child{"fips-unit": {"success"}, "fips-tests": {"success"}} }
	receiptFor := func(shard string, attempt int) receipt {
		r := receipt{source: src, Schema: 1, Shard: shard, Status: "success", Seconds: &seconds}
		r.Attempt = attempt
		switch shard {
		case "core":
			r.Scenarios, r.Steps = 2, 8
		case "native":
			r.CryptoMode = cryptoModePrefix + "1.0"
		}
		return r
	}
	jobs := testMatrix(t, fullMatrix)
	for _, tc := range []struct {
		name   string
		change func([]receipt) []receipt
	}{
		{"missing", func(r []receipt) []receipt { return r[:2] }},
		{"duplicate", func(r []receipt) []receipt { return append(r, r[0]) }},
		{"unselected", func(r []receipt) []receipt { return append(r, receiptFor("other", 2)) }},
		{"wrong tree", func(r []receipt) []receipt { r[0].Tree = "other"; return r }},
		{"wrong run", func(r []receipt) []receipt { r[0].Run = "other"; return r }},
		{"wrong attempt", func(r []receipt) []receipt { r[0].Attempt = 3; return r }},
		{"missing seconds", func(r []receipt) []receipt { r[0].Seconds = nil; return r }},
		{"missing crypto mode", func(r []receipt) []receipt { r[1].CryptoMode = ""; return r }},
		{"missing scenario proof", func(r []receipt) []receipt { r[2].Steps = 0; return r }},
		{"latest failure", func(r []receipt) []receipt {
			later := receiptFor("native", 2)
			later.Status = "failure"
			return append(r, later)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := tc.change([]receipt{receiptFor("unit", 2), receiptFor("native", 1), receiptFor("core", 1)})
			if _, err := validate(jobs, input, outcomes(), src, true, true); err == nil {
				t.Fatal("invalid receipt set passed")
			}
		})
	}
	input := []receipt{receiptFor("unit", 2), receiptFor("native", 1), receiptFor("core", 1)}
	report, err := validate(jobs, input, outcomes(), src, true, true)
	if err != nil || !report.Passed || len(report.Shards) != 3 || report.Shards[0].Shard != "core" {
		t.Fatalf("partial rerun = %+v, %v", report, err)
	}
	for _, state := range []string{"failure", "cancelled", "skipped", ""} {
		children := outcomes()
		children["fips-tests"] = child{state}
		if _, err := validate(jobs, input, children, src, true, true); err == nil {
			t.Errorf("FIPS suite job reported %q and validation passed", state)
		}
	}
}

func TestUnitFIPSMatrixRequiresOnlySelectedShards(t *testing.T) {
	none := testMatrix(t, `{"include":[]}`)
	src := source{Attempt: 1}
	skipped := map[string]child{"fips-unit": {"skipped"}, "fips-tests": {"skipped"}}
	if result, err := validate(none, nil, skipped, src, false, false); err != nil || len(result.Shards) != 0 {
		t.Fatalf("empty selection = %+v, %v", result, err)
	}
	tests := []string{
		`{"include":[]}`,
		`{"include":[{"shard":"unit","partition":"unit","timeout":75}]}`,
		`{"include":[{"shard":"native","partition":"native","timeout":75}]}`,
		`{"include":[{"shard":"native","partition":"","timeout":60}]}`,
		strings.ReplaceAll(fullMatrix, `"core"`, `"native"`),
	}
	for _, raw := range tests {
		if _, err := catalogue(testMatrix(t, raw), true, true); err == nil {
			t.Errorf("invalid full matrix passed: %s", raw)
		}
	}
}
