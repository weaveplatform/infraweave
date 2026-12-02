package repofiles

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const commit = "0123456789abcdef0123456789abcdef01234567"

// TestUnitMergeMatchesTheFixture holds Merge to testdata/reads.json, the
// fixture the selection plan's reader decodes too.
func TestUnitMergeMatchesTheFixture(t *testing.T) {
	m, err := Merge(filepath.Join(Root(t), "test", "repofiles", "testdata", "records"), commit)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want, err := Read(t, "test/repofiles/testdata/reads.json")
	if err != nil {
		t.Fatal(err)
	}
	if string(got)+"\n" != strings.ReplaceAll(string(want), "\r\n", "\n") {
		t.Errorf("merged\n%s\nwant\n%s", got, want)
	}
}

func TestUnitMergeOfNothingIsAnEmptyMap(t *testing.T) {
	m, err := Merge(t.TempDir(), commit)
	if err != nil {
		t.Fatal(err)
	}
	got, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"schema":1,"commit":"` + commit + `","reads":{}}`; string(got) != want {
		t.Errorf("merged %s; want %s", got, want)
	}
}

func TestUnitMergeRefusesBadRecordings(t *testing.T) {
	if _, err := Merge(t.TempDir(), "HEAD"); !errors.Is(err, ErrRecording) {
		t.Errorf("short commit: %v", err)
	}
	if _, err := Merge(filepath.Join(t.TempDir(), "missing"), commit); !errors.Is(err, ErrRecording) {
		t.Errorf("missing directory: %v", err)
	}
	for name, line := range map[string]string{
		"syntax":  `{"package":`,
		"unknown": `{"package":"a","path":"b","kind":"file","os":"linux"}`,
		"kind":    `{"package":"a","path":"b","kind":"link"}`,
		"root":    `{"package":".","path":"b","kind":"file"}`,
		"above":   `{"package":"a","path":"../b","kind":"file"}`,
		"long":    `{"package":"a","path":"` + strings.Repeat("x", 2<<20) + `","kind":"file"}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "a.jsonl"), []byte(line+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Merge(dir, commit); !errors.Is(err, ErrRecording) {
				t.Errorf("Merge = %v; want ErrRecording", err)
			}
		})
	}
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "directory.jsonl"), 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := Merge(dir, commit); !errors.Is(err, ErrRecording) {
		t.Errorf("unreadable recording: %v", err)
	}
}
