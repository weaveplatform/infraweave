package main

import (
	"bytes"
	"path/filepath"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/test/lab/suite"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func TestUnitMatrixIncludesNativeAndEveryCataloguePartitionExactlyOnce(t *testing.T) {
	m, err := matrix()
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := suite.Load()
	if err != nil {
		t.Fatal(err)
	}
	jobs := m["include"]
	actual := make([]string, 0, len(jobs))
	expected := make([]string, 0, 1+len(catalog.Partitions().PullRequest))
	expected = append(expected, "native")
	for _, partition := range catalog.Partitions().PullRequest {
		expected = append(expected, partition.Name)
	}
	for _, job := range jobs {
		actual = append(actual, job.Shard)
		if job.Shard == "native" && job.Partition != "" || job.Shard != "native" && job.Partition != job.Shard {
			t.Errorf("shard %q selects unintended partition %q", job.Shard, job.Partition)
		}
		if job.Timeout <= 60 || job.Timeout > 90 {
			t.Errorf("shard %q has unbounded or insufficient job budget %d", job.Shard, job.Timeout)
		}
	}
	if !slices.Equal(actual, expected) {
		t.Fatalf("matrix jobs=%v; need native plus complete catalogue=%v", actual, expected)
	}
}

// The matrix is byte for byte the one infraweave-lab matrix prints, which
// holds itself to the same golden file.
func TestUnitMatrixMatchesTheLabGolden(t *testing.T) {
	var out bytes.Buffer
	if err := write(&out); err != nil {
		t.Fatal(err)
	}
	golden, err := repofiles.Read(t, filepath.Join("internal/devtools/lab/testdata", "matrix.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(out.Bytes(), golden) {
		t.Errorf("fips-matrix printed\n%s\nthe lab's golden matrix is\n%s", out.Bytes(), golden)
	}
}
