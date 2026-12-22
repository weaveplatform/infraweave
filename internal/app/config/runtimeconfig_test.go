package config

import (
	"strings"
	"testing"
)

func TestUnitRuntimeConfigUnknownKeys(t *testing.T) {
	if got := Defaults().Runs.RuntimeConfig.UnknownKeys; got != "warn" {
		t.Fatalf("default unknown keys = %q", got)
	}
	t.Setenv("INFRAWEAVE_RUNS_RUNTIME_CONFIG_UNKNOWN_KEYS", "reject")
	c, err := loadArgs(t)
	if err != nil || c.Runs.RuntimeConfig.UnknownKeys != "reject" {
		t.Fatalf("plural setting: %+v, %v", c, err)
	}
	t.Setenv("INFRAWEAVE_RUNS_RUNTIME_CONFIG_UNKNOWN_KEYS", "ignore")
	if _, err := loadArgs(t); err == nil || !strings.Contains(err.Error(), "runs.runtime_config.unknown_keys") {
		t.Fatalf("invalid unknown-key policy: %v", err)
	}
}

func TestUnitRuntimeConfigSourceArchiveSize(t *testing.T) {
	if got := Defaults().Runs.Source.MaxArchiveSize; got != 2<<30 {
		t.Fatalf("default source archive bound = %d", got)
	}
	t.Setenv("INFRAWEAVE_RUNS_SOURCE_MAX_ARCHIVE_SIZE", "1048576")
	c, err := loadArgs(t)
	if err != nil || c.Runs.Source.MaxArchiveSize != 1<<20 {
		t.Fatalf("source archive bound: %+v, %v", c.Runs.Source, err)
	}
	t.Setenv("INFRAWEAVE_RUNS_SOURCE_MAX_ARCHIVE_SIZE", "0")
	if _, err := loadArgs(t); err == nil || !strings.Contains(err.Error(), "runs.source.max_archive_size") {
		t.Fatalf("a bound that admits nothing: %v", err)
	}
}
