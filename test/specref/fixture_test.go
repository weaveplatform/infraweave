package specref

import "testing"

// filePerm is the mode the tests write reference files with.
const filePerm = 0o600

func fixtureSources(t *testing.T) *Sources {
	t.Helper()
	src, err := FixtureSources()
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func fixtureMappingParsed(t *testing.T) *Mapping {
	t.Helper()
	m, err := ParseMapping([]byte(FixtureMapping))
	if err != nil {
		t.Fatal(err)
	}
	return m
}
