package runnerimage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// fixtureBake is a bake file with a variable, a server target and the
// two runner blocks.
const fixtureBake = `variable "BAKE_TAG" { default = "dev" }

target "server" {
  context = "dist"
}

target "_runner" {
  platforms = ["linux/amd64", "linux/arm64"]
}

target "runner" {
  name     = "runner-${kind}"
  inherits = ["_runner"]
  matrix   = { kind = ["a"] }
  context  = "deploy/images/runner-${kind}"
}
`

// recipeFixture is a root holding a deploy/images of every kind of file
// the recipe includes or leaves out, and bake as deploy/docker-bake.hcl.
func recipeFixture(t *testing.T, bake string) string {
	t.Helper()
	root := t.TempDir()
	for rel, content := range map[string]string{
		"versions.json": "{}\n", "contract.sh": "#!/bin/sh\n", "README.md": "notes\n",
		"images.lock.json": "{}\n", "upstream.json": "{}\n", "runner-a/Dockerfile": "FROM scratch\n",
		"runner-a-b/Dockerfile": "FROM scratch\n", "runner-a/__pycache__/x.pyc": "x", "tests/t.sh": "true\n",
	} {
		writeFile(t, root, Directory+"/"+rel, content)
	}
	writeFile(t, root, image.BakeFile, bake)
	return root
}

func TestUnitRecipeOfAFixture(t *testing.T) {
	// Included, in order: contract.sh, runner-a/Dockerfile,
	// runner-a-b/Dockerfile, tests/t.sh, versions.json, then the _runner
	// and runner blocks. Ordering whole strings puts runner-a-b/ first and
	// gives another hash.
	const want = "41a7d8890128a3a0ebd9f5066f6daa1cd55fb7783c8f07502470a27aa07cb6c0"
	if got, err := Recipe(recipeFixture(t, fixtureBake)); err != nil || got != want {
		t.Errorf("Recipe = %s, %v; want %s", got, err, want)
	}
	if _, err := Recipe(t.TempDir()); err == nil {
		t.Error("a root without deploy/images has a recipe")
	}
	if _, err := Recipe(recipeFixture(t, "target \"runner\" {\n")); err == nil {
		t.Error("a bake file that does not parse has a recipe")
	}
}

func TestUnitRecipeIgnoresTheOtherTargetsAndVariables(t *testing.T) {
	want, err := Recipe(recipeFixture(t, fixtureBake))
	if err != nil {
		t.Fatal(err)
	}
	for _, edit := range [][2]string{
		{`context = "dist"`, `context = "dist-cover"`},
		{`default = "dev"`, `default = "other"`},
		{"target \"server\" {", "# a comment\ntarget \"server\" {"},
	} {
		bake := strings.Replace(fixtureBake, edit[0], edit[1], 1)
		if got, err := Recipe(recipeFixture(t, bake)); err != nil || got != want {
			t.Errorf("%s -> %s changed the recipe: %s, %v", edit[0], edit[1], got, err)
		}
	}
}

func TestUnitRecipeFollowsTheRunnerBlocks(t *testing.T) {
	want, err := Recipe(recipeFixture(t, fixtureBake))
	if err != nil {
		t.Fatal(err)
	}
	for _, edit := range [][2]string{
		{`platforms = ["linux/amd64", "linux/arm64"]`, `platforms = ["linux/amd64"]`},
		{`kind = ["a"]`, `kind = ["a", "b"]`},
	} {
		bake := strings.Replace(fixtureBake, edit[0], edit[1], 1)
		if got, err := Recipe(recipeFixture(t, bake)); err != nil || got == want {
			t.Errorf("%s -> %s kept the recipe: %s, %v", edit[0], edit[1], got, err)
		}
	}
	root := recipeFixture(t, fixtureBake)
	if err := os.Remove(filepath.Join(root, filepath.FromSlash(image.BakeFile))); err != nil {
		t.Fatal(err)
	}
	if got, err := Recipe(root); err != nil || got == want {
		t.Errorf("a root without the bake file kept the recipe: %s, %v", got, err)
	}
}

func TestUnitRecipeSurvivesItsLocationAndOutputPinChanges(t *testing.T) {
	want, err := Recipe(repofiles.Root(t))
	if err != nil {
		t.Fatal(err)
	}
	root := copyRepository(t, filepath.Join(t.TempDir(), "tests", "runner-checkout"))
	if got, err := Recipe(root); err != nil || got != want {
		t.Fatalf("a copy below tests/runner-checkout: %s, %v; want %s", got, err, want)
	}
	writeFile(t, root, Directory+"/images.lock.json", `{"different":"published outputs"}`+"\n")
	writeFile(t, root, Directory+"/README.md", "Different operational documentation\n")
	if got, err := Recipe(root); err != nil || got != want {
		t.Errorf("a rewritten lock and README changed the recipe: %s, %v", got, err)
	}
	writeFile(t, root, Directory+"/runner-terraform/Dockerfile",
		readFile(t, root, Directory+"/runner-terraform/Dockerfile")+"\n# changed recipe\n")
	if got, err := Recipe(root); err != nil || got == want {
		t.Errorf("a changed Dockerfile kept the recipe: %s, %v", got, err)
	}
}

// versions is a valid versions.json at revision.
func versions(revision string) string {
	return `{"schema": 1, "revision": ` + revision + `, "base": "alpine:3.25.0@sha256:` + strings.Repeat("0", 64) + `", "tools": {}}` + "\n"
}

// gitRepository is a Git repository whose one commit holds files, keyed
// by their paths below deploy/images, and tools that run git in it.
func gitRepository(t *testing.T, files map[string]string) (string, image.Tools) {
	t.Helper()
	root := t.TempDir()
	for rel, content := range files {
		writeFile(t, root, Directory+"/"+rel, content)
	}
	git(t, root, "init", "-q")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "base")
	return root, image.DefaultTools(root)
}

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", append([]string{
		"-c", "user.name=fixture", "-c", "user.email=fixture@example.com", "-c", "commit.gpgsign=false",
		"-c", "core.hooksPath=" + os.DevNull, "-c", "init.defaultBranch=main", "-c", "core.autocrlf=false",
	}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestUnitRecipeAtReadsTheRevisionsTree(t *testing.T) {
	root, tools := gitRepository(t, map[string]string{
		"versions.json": versions("1"), "README.md": "notes\n", "runner-a/Dockerfile": "FROM scratch\n",
		"runner-a-b/Dockerfile": "FROM scratch\n", "tests/t.sh": "true\n",
	})
	writeFile(t, root, "outside.txt", "not below deploy/images\n")
	committed, err := Recipe(root)
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, Directory+"/runner-a/Dockerfile", "FROM scratch\n# uncommitted\n")
	at, err := RecipeAt(t.Context(), tools, "HEAD")
	if err != nil || at != committed {
		t.Errorf("RecipeAt(HEAD) = %s, %v; want the committed tree's %s", at, err, committed)
	}
	if now, _ := Recipe(root); now == at {
		t.Error("the uncommitted change did not change the working tree's recipe")
	}
	if _, err := RecipeAt(t.Context(), tools, "no-such-revision"); err == nil {
		t.Error("an unknown revision has a recipe")
	}
}

func TestUnitValidateRevisionRefusesAChangedRecipeAtTheSameRevision(t *testing.T) {
	root, tools := gitRepository(t, map[string]string{
		"versions.json": versions("1"), "images.lock.json": "{}\n", "runner-a/Dockerfile": "FROM scratch\n",
	})
	if err := ValidateRevision(t.Context(), tools, "HEAD"); err != nil {
		t.Errorf("an unchanged recipe: %v", err)
	}
	writeFile(t, root, Directory+"/runner-a/Dockerfile", "FROM scratch\n# changed\n")
	err := ValidateRevision(t.Context(), tools, "HEAD")
	wantError(t, "a changed recipe at the same revision", err,
		"a changed recipe must advance versions.json revision; released tags are immutable")
	writeFile(t, root, Directory+"/versions.json", versions("0"))
	err = ValidateRevision(t.Context(), tools, "HEAD")
	wantError(t, "an invalid current versions.json", err, "unsupported input schema or revision")
}

func TestUnitValidateRevisionAllowsABaseWithoutALock(t *testing.T) {
	root, tools := gitRepository(t, map[string]string{
		"versions.json": versions("1"), "runner-a/Dockerfile": "FROM scratch\n",
	})
	writeFile(t, root, Directory+"/runner-a/Dockerfile", "FROM scratch\n# changed\n")
	if err := ValidateRevision(t.Context(), tools, "HEAD"); err != nil {
		t.Errorf("a base that published nothing: %v", err)
	}
}

func TestUnitValidateRevisionAllowsAnAdvancedRevision(t *testing.T) {
	root, tools := gitRepository(t, map[string]string{
		"versions.json": versions("1"), "images.lock.json": "{}\n", "runner-a/Dockerfile": "FROM scratch\n",
	})
	writeFile(t, root, Directory+"/runner-a/Dockerfile", "FROM scratch\n# changed\n")
	writeFile(t, root, Directory+"/versions.json", versions("2"))
	if err := ValidateRevision(t.Context(), tools, "HEAD"); err != nil {
		t.Errorf("an advanced revision: %v", err)
	}

	root, tools = gitRepository(t, map[string]string{
		"versions.json": "{", "images.lock.json": "{}\n", "runner-a/Dockerfile": "FROM scratch\n",
	})
	writeFile(t, root, Directory+"/versions.json", versions("2"))
	err := ValidateRevision(t.Context(), tools, "HEAD")
	wantError(t, "a malformed base versions.json", err, "versions.json at HEAD")
}

func TestUnitRecipeAtOfARevisionWithoutTheBakeFile(t *testing.T) {
	root, tools := gitRepository(t, map[string]string{
		"versions.json": versions("1"), "runner-a/Dockerfile": "FROM scratch\n",
	})
	without, err := Recipe(root)
	if err != nil {
		t.Fatal(err)
	}
	if at, err := RecipeAt(t.Context(), tools, "HEAD"); err != nil || at != without {
		t.Errorf("RecipeAt(HEAD) without a bake file = %s, %v; want %s", at, err, without)
	}
	writeFile(t, root, image.BakeFile, fixtureBake)
	with, err := Recipe(root)
	if err != nil || with == without {
		t.Fatalf("the bake file's runner blocks did not change the recipe: %s, %v", with, err)
	}
	if at, err := RecipeAt(t.Context(), tools, "HEAD"); err != nil || at != without {
		t.Errorf("RecipeAt(HEAD) read the uncommitted bake file: %s, %v", at, err)
	}
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "bake")
	if at, err := RecipeAt(t.Context(), tools, "HEAD"); err != nil || at != with {
		t.Errorf("RecipeAt(HEAD) with the bake file = %s, %v; want %s", at, err, with)
	}
	writeFile(t, root, image.BakeFile, "target \"runner\" {\n")
	git(t, root, "add", "-A")
	git(t, root, "commit", "-q", "-m", "broken")
	if _, err := RecipeAt(t.Context(), tools, "HEAD"); err == nil {
		t.Error("a revision whose bake file does not parse has a recipe")
	}
}
