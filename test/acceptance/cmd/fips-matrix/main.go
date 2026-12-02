package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/weaveplatform/infraweave/test/lab/suite"
)

type shard struct {
	Shard     string `json:"shard"`
	Partition string `json:"partition"`
	Timeout   int    `json:"timeout"`
}

// jobBudget is every shard's Actions budget in minutes: the Makefile's
// sixty-minute Go package deadline for accept and accept-native, plus
// setup, compilation and coverage upload, so the Go deadline, which names
// the test still running, always fires before Actions cancels the job.
const jobBudget = 75

func matrix() (map[string][]shard, error) {
	catalog, err := suite.Load()
	if err != nil {
		return nil, fmt.Errorf("suite files: %w", err)
	}
	partitions := catalog.Partitions().PullRequest
	jobs := make([]shard, 0, 1+len(partitions))
	jobs = append(jobs, shard{Shard: "native", Timeout: jobBudget})
	for _, partition := range partitions {
		jobs = append(jobs, shard{Shard: partition.Name, Partition: partition.Name, Timeout: jobBudget})
	}
	return map[string][]shard{"include": jobs}, nil
}

func write(w io.Writer) error {
	m, err := matrix()
	if err != nil {
		return err
	}
	if err := json.NewEncoder(w).Encode(m); err != nil {
		return fmt.Errorf("write the matrix: %w", err)
	}
	return nil
}

func main() {
	if err := write(os.Stdout); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
