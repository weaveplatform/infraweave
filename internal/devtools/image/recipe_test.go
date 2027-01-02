package image

import (
	"regexp"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

func TestUnitRecipeIsTheDockerfileAndTheBinarySums(t *testing.T) {
	const want = "sha256:76bc603a4a1a7f61ee35eb8862b7d2c6fa7d1ce53055474a52a9edbb0ca08e34"
	if got := Recipe([]byte("FROM scratch\n"), []byte("one\n")); got != want {
		t.Errorf("Recipe = %s; want %s", got, want)
	}
	if Recipe([]byte("FROM scratch\n"), []byte("two\n")) == want {
		t.Error("other sums gave the same recipe")
	}
	f := newFixture(t)
	server, err := TargetRecipe(f.root, TargetServer, "dist")
	if err != nil {
		t.Fatal(err)
	}
	worker, err := TargetRecipe(f.root, TargetWorker, "dist")
	if err != nil {
		t.Fatal(err)
	}
	cover, err := TargetRecipe(f.root, TargetServerCover, "dist-cover")
	if err != nil {
		t.Fatal(err)
	}
	if server == worker || server == cover {
		t.Errorf("server %s, worker %s and server-cover %s are not three recipes", server, worker, cover)
	}
	if _, err := TargetRecipe(f.root, "runner-terraform", "dist"); err == nil || !strings.Contains(err.Error(), "neither a server nor a worker target") {
		t.Errorf("a runner target: %v", err)
	}
}

func TestUnitBothDockerfilesShareOneDigestPinnedBase(t *testing.T) {
	pinnedBase := regexp.MustCompile(`@sha256:[0-9a-f]{64} AS base$`)
	var bases []string
	for _, file := range []string{ServerDockerfile, WorkerDockerfile} {
		raw, err := repofiles.Read(t, file)
		if err != nil {
			t.Fatal(err)
		}
		var from, external []string
		// A Windows checkout ends each line with CRLF.
		for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
			if !strings.HasPrefix(line, "FROM ") {
				continue
			}
			from = append(from, line)
			if !strings.HasPrefix(line, "FROM base ") {
				external = append(external, line)
			}
		}
		if len(external) != 1 || !pinnedBase.MatchString(external[0]) {
			t.Errorf("%s: the FROM lines that name no stage of the file are %q; want one pinned by digest AS base", file, external)
			continue
		}
		if last := from[len(from)-1]; last != "FROM base AS release" {
			t.Errorf("%s: the last stage is %q; a build that names no stage would not build the release image", file, last)
		}
		bases = append(bases, external[0])
	}
	if len(bases) == 2 && bases[0] != bases[1] {
		t.Errorf("the server and worker images have different bases: %q and %q", bases[0], bases[1])
	}
}
