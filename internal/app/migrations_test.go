package app

import (
	"bufio"
	"bytes"
	_ "embed"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/internal/platform/sql/migrate"
)

// releasedMigrations lists every migration file of a published release, a
// "stream file sha256" line each. A database records the same checksum, and
// a changed one stops it from starting on the next release, so a line is
// only ever added, once a release carries its file.
//
//go:embed testdata/released_migrations.txt
var releasedMigrations []byte

// releasedProblems lists each file of released that streams no longer
// embed as released names it. A file released does not name is free to
// change.
func releasedProblems(t *testing.T, released []byte, streams []migrate.Stream) []string {
	t.Helper()
	embedded := map[string]string{}
	for _, s := range streams {
		files, err := s.Load()
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			embedded[fmt.Sprintf("%s %05d_%s.sql", s.Name, f.Version, f.Name)] = hex.EncodeToString(f.Checksum)
		}
	}
	var out []string
	sc := bufio.NewScanner(bytes.NewReader(released))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) != 3 {
			t.Fatalf("released migration %q is not a stream, a file and a checksum", sc.Text())
		}
		file := fields[0] + " " + fields[1]
		switch sum, ok := embedded[file]; {
		case !ok:
			out = append(out, file+": released, and missing")
		case sum != fields[2]:
			out = append(out, file+": released, and changed; put the change in a new file")
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestUnitReleasedMigrationsUnchanged checks that every registered stream
// still embeds each released file byte for byte.
func TestUnitReleasedMigrationsUnchanged(t *testing.T) {
	if len(bytes.TrimSpace(releasedMigrations)) == 0 {
		t.Fatal("no released migration is listed")
	}
	if got := releasedProblems(t, releasedMigrations, Streams()); len(got) != 0 {
		t.Errorf("migration problems:\n%s", strings.Join(got, "\n"))
	}
}

func TestUnitReleasedProblems(t *testing.T) {
	const (
		created  = "CREATE TABLE a (id int);\n"
		released = "s 00001_a.sql c2de7559380e5ebf65caa7d59e166558e80243cf7e70006cc98d1593d94203c1\n"
	)
	for name, c := range map[string]struct {
		files map[string]string
		want  []string
	}{
		"unchanged": {files: map[string]string{"00001_a.sql": created}},
		"a later file alters a released table": {files: map[string]string{
			"00001_a.sql": created,
			"00002_b.sql": "ALTER TABLE a ADD COLUMN b int;\n",
		}},
		"changed": {
			files: map[string]string{"00001_a.sql": "CREATE TABLE a (id bigint);\n"},
			want:  []string{"s 00001_a.sql: released, and changed; put the change in a new file"},
		},
		"renamed": {
			files: map[string]string{"00001_b.sql": created},
			want:  []string{"s 00001_a.sql: released, and missing"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			files := fstest.MapFS{}
			for n, body := range c.files {
				files[n] = &fstest.MapFile{Data: []byte(body)}
			}
			got := releasedProblems(t, []byte(released), []migrate.Stream{{Name: "s", Files: files}})
			if !slices.Equal(got, c.want) {
				t.Errorf("problems = %q, want %q", got, c.want)
			}
		})
	}
}
