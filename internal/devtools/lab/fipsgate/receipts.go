package fipsgate

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const cryptoModePrefix = "FIPS 140-3 mode only, Go Cryptographic Module v"

var errReceipt = errors.New("FIPS gate")

type source struct {
	Head     string `json:"head"`
	Base     string `json:"base"`
	Checkout string `json:"checkout"`
	Tree     string `json:"tree"`
	Run      string `json:"run"`
	Attempt  int    `json:"attempt"`
}

type receipt struct {
	source
	Schema     int    `json:"schema"`
	Shard      string `json:"shard"`
	Status     string `json:"status"`
	Seconds    *int64 `json:"seconds"`
	Scenarios  int    `json:"scenarios,omitempty"`
	Steps      int    `json:"steps,omitempty"`
	CryptoMode string `json:"cryptoMode,omitempty"`
}

type matrix struct {
	Include []struct {
		Shard     string `json:"shard"`
		Partition string `json:"partition"`
		Timeout   int    `json:"timeout"`
	} `json:"include"`
}

type child struct {
	Result string `json:"result"`
}

type summary struct {
	Passed bool      `json:"passed"`
	Source source    `json:"source"`
	Shards []receipt `json:"shards"`
}

func catalogue(jobs matrix, unit, everything bool) (map[string]bool, error) {
	if jobs.Include == nil {
		return nil, fmt.Errorf("%w: missing include in matrix", errReceipt)
	}
	expected := map[string]bool{}
	for _, job := range jobs.Include {
		partition := job.Shard
		if job.Shard == "native" {
			partition = ""
		}
		if expected[job.Shard] || job.Shard == "unit" {
			return nil, fmt.Errorf("%w: duplicate matrix shard %q", errReceipt, job.Shard)
		}
		if job.Shard == "" || job.Partition != partition || job.Timeout <= 60 || job.Timeout > 90 {
			return nil, fmt.Errorf("%w: invalid selector or budget for %q", errReceipt, job.Shard)
		}
		expected[job.Shard] = true
	}
	if everything && (!unit || !expected["native"]) {
		return nil, fmt.Errorf("%w: incomplete matrix for a full run", errReceipt)
	}
	if unit {
		expected["unit"] = true
	}
	return expected, nil
}

func validate(jobs matrix, results []receipt, children map[string]child, src source, unit, everything bool) (summary, error) {
	expected, err := catalogue(jobs, unit, everything)
	if err != nil {
		return summary{}, err
	}
	for name, runs := range map[string]bool{"fips-unit": unit, "fips-tests": len(jobs.Include) > 0} {
		want := "skipped"
		if runs {
			want = "success"
		}
		if children[name].Result != want {
			return summary{}, fmt.Errorf("%w: %s did not report %s", errReceipt, name, want)
		}
	}
	selected, err := latestReceipts(results, expected, src)
	if err != nil {
		return summary{}, err
	}
	proven := make([]receipt, 0, len(expected))
	for _, name := range slices.Sorted(maps.Keys(expected)) {
		result, ok := selected[name]
		if !ok {
			return summary{}, fmt.Errorf("%w: missing receipt for %s", errReceipt, name)
		}
		if err := result.proof(); err != nil {
			return summary{}, err
		}
		proven = append(proven, result)
	}
	return summary{Passed: true, Source: src, Shards: proven}, nil
}

func latestReceipts(results []receipt, expected map[string]bool, src source) (map[string]receipt, error) {
	seen := map[struct {
		shard   string
		attempt int
	}]bool{}
	selected := map[string]receipt{}
	for _, result := range results {
		key := struct {
			shard   string
			attempt int
		}{result.Shard, result.Attempt}
		if !expected[result.Shard] || result.Attempt < 1 || result.Attempt > src.Attempt {
			return nil, fmt.Errorf("%w: unexpected shard or run attempt", errReceipt)
		}
		if seen[key] {
			return nil, fmt.Errorf("%w: duplicate receipt for %s attempt %d", errReceipt, key.shard, key.attempt)
		}
		seen[key] = true
		identity := result.source
		identity.Attempt = src.Attempt
		if identity != src || result.Schema != 1 || result.Seconds == nil || *result.Seconds < 0 {
			return nil, fmt.Errorf("%w: invalid receipt or mismatched tested source for %s", errReceipt, result.Shard)
		}
		if result.Attempt > selected[result.Shard].Attempt {
			selected[result.Shard] = result
		}
	}
	return selected, nil
}

func (r receipt) proof() error {
	switch {
	case r.Status != "success":
		return fmt.Errorf("%w: latest execution of %s did not succeed", errReceipt, r.Shard)
	case r.Shard == "unit":
		return nil
	case r.Shard == "native":
		if !strings.HasPrefix(r.CryptoMode, cryptoModePrefix) {
			return fmt.Errorf("%w: missing native application crypto proof", errReceipt)
		}
	case r.Scenarios <= 0 || r.Steps <= 0:
		return fmt.Errorf("%w: missing scenario execution proof for %s", errReceipt, r.Shard)
	}
	return nil
}
