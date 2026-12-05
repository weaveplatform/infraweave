package buildinputs_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/test/buildinputs"
)

// listing writes the files of a main module and returns go list's output
// for its main package and the module's library, plus a standard library
// package and another module's, which Stat leaves alone.
func listing(t *testing.T, sum bool) (string, string) {
	t.Helper()
	dir := t.TempDir()
	for _, f := range []string{"go.mod", "cmd/app/main.go", "lib/lib.go", "lib/asm_amd64.s", "lib/schema.sql"} {
		path := filepath.Join(dir, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(f), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if sum {
		if err := os.WriteFile(filepath.Join(dir, "go.sum"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	main := map[string]any{"Main": true, "GoMod": filepath.Join(dir, "go.mod")}
	var b strings.Builder
	enc := json.NewEncoder(&b)
	for _, p := range []map[string]any{
		{"Dir": "/goroot/src/fmt", "GoFiles": []string{"print.go"}},
		{"Dir": "/mod/other", "Module": map[string]any{"GoMod": "/mod/go.mod"}, "GoFiles": []string{"other.go"}},
		{"Dir": filepath.Join(dir, "lib"), "Module": main, "GoFiles": []string{"lib.go"}, "SFiles": []string{"asm_amd64.s"}, "EmbedFiles": []string{"schema.sql"}},
		{"Dir": filepath.Join(dir, "cmd", "app"), "Module": main, "GoFiles": []string{"main.go"}},
	} {
		if err := enc.Encode(p); err != nil {
			t.Fatal(err)
		}
	}
	return dir, b.String()
}

func TestUnitStatStatsEveryMainModuleFileTheBuildReads(t *testing.T) {
	for _, sum := range []bool{true, false} {
		_, out := listing(t, sum)
		if n, err := buildinputs.Stat(strings.NewReader(out)); err != nil || n != 6 {
			t.Errorf("go.sum %v: stat'd %d: %v", sum, n, err)
		}
	}
	if !slices.Equal(buildinputs.Args("./cmd/a", "./cmd/b")[:2], []string{"list", "-deps"}) ||
		!strings.HasPrefix(buildinputs.Args()[2], "-json=Dir,Module,") || len(buildinputs.Args("./cmd/a")) != 4 {
		t.Errorf("args %v", buildinputs.Args("./cmd/a"))
	}
}

func TestUnitStatRefusesOutputThatIsNoListingAndFilesItCannotStat(t *testing.T) {
	if _, err := buildinputs.Stat(strings.NewReader("{")); !errors.Is(err, buildinputs.ErrInputs) {
		t.Errorf("a truncated listing: %v", err)
	}
	dir, out := listing(t, true)
	if err := os.Remove(filepath.Join(dir, "lib", "schema.sql")); err != nil {
		t.Fatal(err)
	}
	if _, err := buildinputs.Stat(strings.NewReader(out)); !errors.Is(err, buildinputs.ErrInputs) || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing embedded file: %v", err)
	}
	// A go.mod path whose directory is a file makes go.sum unreachable.
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{"Dir": file, "Module": map[string]any{"Main": true, "GoMod": filepath.Join(file, "go.mod")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := buildinputs.Stat(strings.NewReader(string(raw))); !errors.Is(err, buildinputs.ErrInputs) {
		t.Errorf("a go.mod below a file: %v", err)
	}
}
