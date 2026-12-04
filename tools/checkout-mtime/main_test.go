package main

import (
	"testing"
	"time"
)

func TestUnitFileTimesUseTheNewestCommitForEachPath(t *testing.T) {
	log := []byte("\x001797000000\x00\x00\nnew docs.md\x00same.go\x00" +
		"\x001796000000\x00\x00\nold.go\x00same.go\x00")
	times, err := fileTimes(log)
	if err != nil {
		t.Fatal(err)
	}
	for file, want := range map[string]int64{"new docs.md": 1797000000, "same.go": 1797000000, "old.go": 1796000000} {
		if got := times[file]; !got.Equal(time.Unix(want, 0)) {
			t.Errorf("%s: got %s, want %d", file, got, want)
		}
	}
}
