package specref

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	refgen "github.com/weaveplatform/infraweave/test/specref"
)

var update = flag.Bool("update", false, "rewrite golden files")

// Type constructors for schemas built on the generator's fixture.
var (
	tID     = named(refgen.KindScalar, "ID")
	tString = named(refgen.KindScalar, "String")
	tInt    = named(refgen.KindScalar, "Int")
)

func named(kind, name string) refgen.TypeRef { return refgen.TypeRef{Kind: kind, Name: name} }
func nn(t refgen.TypeRef) refgen.TypeRef     { return refgen.TypeRef{Kind: refgen.KindNonNull, OfType: &t} }
func obj(name string) refgen.TypeRef         { return named(refgen.KindObject, name) }

func field(name string, t refgen.TypeRef, args ...refgen.InputValue) refgen.Field {
	return refgen.Field{Name: name, Type: t, Args: args, Description: "The " + name + " field."}
}

func deprecated(f refgen.Field, reason string) refgen.Field {
	f.IsDeprecated, f.DeprecationReason = true, reason
	return f
}

func strPtr(s string) *string { return &s }

func fixtureSchema() *refgen.Schema { return refgen.FixtureSchema() }

func fixtureLock() *refgen.Lock { return refgen.FixtureLock() }

// writeFixtureDir lays the generator's fixture sources out as a Deploy
// reference directory.
func writeFixtureDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := refgen.WriteFixture(dir); err != nil {
		t.Fatal(err)
	}
	return dir
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("internal/devtools/specref/testdata/golden", name)
	if *update {
		out := filepath.Join(repofiles.Root(t), path)
		if err := os.MkdirAll(filepath.Dir(out), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(out, got, filePerm); err != nil {
			t.Fatal(err)
		}
	}
	want, err := repofiles.Read(t, path)
	if err != nil {
		t.Fatalf("%v (run go test -update)", err)
	}
	if !bytes.Equal(want, got) {
		t.Errorf(
			"%s differs from golden; run go test ./internal/devtools/specref -update and review the diff",
			name,
		)
	}
}
