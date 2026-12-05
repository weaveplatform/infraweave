package coverage

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

func TestUnitCollectsGoCountersWithCachedNativeCoverage(t *testing.T) {
	root := t.TempDir()
	current := filepath.Join(root, "current")
	baseline := filepath.Join(root, "previous")
	out := filepath.Join(root, "profiles")
	partition := filepath.Join(current, "cover-accept-core")
	feature := filepath.Join(partition, "by-feature", "features", "core.feature")
	emitCounters(t, buildCoverageFixture(t, root), feature)
	const retained = "example.test/native/runtime.go:1.1,2.3 1 1"
	writeProfileFixture(t, baseline, "native/subprocesses.out", retained)
	writeProfileFixture(t, current, "cover-native/coverage.out", strings.TrimSuffix(retained, "1")+"0")
	if err := Collect(t.Context(), current, baseline, out, "", "example.test"); err != nil {
		t.Fatal(err)
	}
	merged := filepath.Join(root, "coverage.out")
	if err := Merge(t.Context(), out, merged); err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, merged)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "main.go:2.") || !strings.Contains(string(raw), retained) {
		t.Fatalf("merged profile missing feature or cached native evidence:\n%s", raw)
	}
	if err := Merge(t.Context(), current, merged); err != nil {
		t.Fatalf("merge raw counter directories: %v", err)
	}
	metadata, err := filepath.Glob(filepath.Join(feature, "covmeta.*"))
	if err != nil || len(metadata) != 1 {
		t.Fatalf("coverage fixture metadata: %v, %v", metadata, err)
	}
	if err := os.WriteFile(metadata[0], []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Collect(t.Context(), current, "", out, "", "example.test"); err == nil {
		t.Fatal("collect accepted corrupt feature counters")
	}
	if err := Merge(t.Context(), current, merged); err == nil {
		t.Fatal("merge accepted corrupt runtime counters")
	}
}

func TestUnitOverlayCloudRequiresCompleteWorkerEvidence(t *testing.T) {
	root := t.TempDir()
	artifacts := filepath.Join(root, "artifacts")
	worker := filepath.Join(artifacts, "cloud-coverage-workers-aws")
	receiptPath := filepath.Join(worker, "evidence", journal.ResultFile)
	if err := os.MkdirAll(filepath.Dir(receiptPath), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "git", "rev-parse", "HEAD")
	cmd.Dir = repofiles.Root(t)
	revision, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	receipt := journal.Result{Suite: "workers-aws", Revision: strings.TrimSpace(string(revision)), Passed: true}
	if err := journal.WriteJSON(receiptPath, receipt); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, "profiles")
	cover := filepath.Join(worker, "coverage")
	binary := buildCoverageFixture(t, root)
	if err := OverlayCloud(t.Context(), artifacts, out, "example.test"); err == nil || !strings.Contains(err.Error(), "no server snapshot") {
		t.Fatalf("missing server coverage was accepted: %v", err)
	}
	emitCounters(t, binary, filepath.Join(cover, "server"))
	if err := OverlayCloud(t.Context(), artifacts, out, "example.test"); err == nil || !strings.Contains(err.Error(), "no run pod snapshot") {
		t.Fatalf("missing pod coverage was accepted: %v", err)
	}
	emitCounters(t, binary, filepath.Join(cover, "run-pods", "aws"))
	if err := OverlayCloud(t.Context(), artifacts, out, "example.test"); err == nil || !strings.Contains(err.Error(), "list controller snapshots") {
		t.Fatalf("missing controller coverage was accepted: %v", err)
	}
	controller := filepath.Join(cover, "aws", "controller-uid")
	if err := os.MkdirAll(filepath.Dir(controller), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := OverlayCloud(t.Context(), artifacts, out, "example.test"); err == nil || !strings.Contains(err.Error(), "no controller snapshot") {
		t.Fatalf("empty controller directory was accepted: %v", err)
	}
	if err := os.MkdirAll(controller, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := OverlayCloud(t.Context(), artifacts, out, "example.test"); err == nil || !strings.Contains(err.Error(), "incomplete controller snapshot") {
		t.Fatalf("empty controller coverage was accepted: %v", err)
	}
	emitCounters(t, binary, controller)
	if err := OverlayCloud(t.Context(), artifacts, out, "example.test"); err != nil {
		t.Fatal(err)
	}
	profilePath := filepath.Join(out, "cloud", "workers-aws", "runtime.out")
	profile, err := repofiles.Read(t, profilePath)
	if err != nil || !strings.Contains(string(profile), "main.go:2.") {
		t.Fatalf("worker counters were not added to the baseline: %v\n%s", err, profile)
	}
	metadata, err := filepath.Glob(filepath.Join(controller, "covmeta.*"))
	if err != nil || len(metadata) != 1 {
		t.Fatalf("controller metadata: %v, %v", metadata, err)
	}
	if err := os.WriteFile(metadata[0], []byte("invalid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := OverlayCloud(t.Context(), artifacts, out, "example.test"); err == nil {
		t.Fatal("cloud overlay accepted corrupt runtime counters")
	}
	if retained, err := repofiles.Read(t, profilePath); err != nil || string(retained) != string(profile) {
		t.Fatalf("failed overlay replaced the prior worker coverage: %v", err)
	}
}

func TestUnitOverlayCloudRequiresEveryIdentityBeforeReplacingOneCloud(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	artifacts := filepath.Join(root, "artifacts")
	fixture := filepath.Join(artifacts, "cloud-coverage-objectstore-cloud-azure")
	path := filepath.Join(fixture, "evidence", journal.ResultFile)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "git", "rev-parse", "HEAD")
	cmd.Dir = repofiles.Root(t)
	revision, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	receipt := journal.Result{Suite: "objectstore-cloud", Cloud: "azure", Revision: strings.TrimSpace(string(revision)), Passed: true}
	if err := journal.WriteJSON(path, receipt); err != nil {
		t.Fatal(err)
	}
	const stale = "example.test/stale.go:1.1,2.3 1 1"
	const aws = "example.test/aws.go:1.1,2.3 1 1"
	const writer = "example.test/writer.go:1.1,2.3 1 1"
	const deleter = "example.test/deleter.go:1.1,2.3 1 1"
	out := filepath.Join(root, "profiles")
	const azureProfile = "cloud/objectstore-cloud/azure.out"
	const awsProfile = "cloud/objectstore-cloud/aws.out"
	writeProfileFixture(t, out, azureProfile, stale)
	writeProfileFixture(t, out, awsProfile, aws)
	writeProfileFixture(t, fixture, "coverage/writer/coverage.out", writer)
	assertProfile := func(path, want string) {
		t.Helper()
		data, err := repofiles.Read(t, filepath.Join(out, filepath.FromSlash(path)))
		if err != nil || string(data) != "mode: atomic\n"+want+"\n" {
			t.Fatalf("profile %s = %q, %v", path, data, err)
		}
	}
	if err := OverlayCloud(t.Context(), artifacts, out, "example.test"); err == nil || !strings.Contains(err.Error(), "for deleter") {
		t.Fatalf("incomplete identity coverage was accepted: %v", err)
	}
	assertProfile(azureProfile, stale)
	writeProfileFixture(t, fixture, "coverage/deleter/coverage.out", deleter)
	receipt.Dirty = true
	if err := journal.WriteJSON(path, receipt); err != nil {
		t.Fatal(err)
	}
	if err := OverlayCloud(t.Context(), artifacts, out, "example.test"); !errors.Is(err, errProfile) {
		t.Fatalf("coverage from a dirty checkout was accepted: %v", err)
	}
	assertProfile(azureProfile, stale)
	receipt.Dirty = false
	if err := journal.WriteJSON(path, receipt); err != nil {
		t.Fatal(err)
	}
	if err := OverlayCloud(t.Context(), artifacts, out, "example.test"); err != nil {
		t.Fatal(err)
	}
	assertProfile(azureProfile, deleter+"\n"+writer)
	assertProfile(awsProfile, aws)
}

func buildCoverageFixture(t *testing.T, root string) string {
	t.Helper()
	source := filepath.Join(root, "main.go")
	if err := os.WriteFile(source, []byte("package main\nfunc main() { println(\"fixture\") }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(root, "fixture.exe")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-cover", "-covermode=atomic", "-o", binary, source).CombinedOutput(); err != nil {
		t.Fatalf("build coverage fixture: %v\n%s", err, out)
	}
	return binary
}

func emitCounters(t *testing.T, binary, destination string) {
	t.Helper()
	if err := os.MkdirAll(destination, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), binary)
	cmd.Env = append(os.Environ(), "GOCOVERDIR="+destination)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("run coverage fixture: %v\n%s", err, out)
	}
}

func TestUnitCollectReplacesBlocksFromChangedGoSources(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	git := func(args ...string) {
		t.Helper()
		command := exec.CommandContext(t.Context(), "git", args...)
		if raw, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, raw)
		}
	}
	commit := func(message string) {
		t.Helper()
		git("add", "main.go", "notes.txt")
		git("-c", "user.name=Coverage test", "-c", "user.email=coverage@example.test", "commit", "--quiet", "--no-gpg-sign", "-m", message)
	}
	git("init", "--quiet")
	for _, version := range []string{"previous", "current"} {
		for name, contents := range map[string]string{"main.go": "package fixture\n// " + version + "\n", "notes.txt": version} {
			if err := os.WriteFile(name, []byte(contents), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		commit(version)
	}
	writeProfileFixture(t, "baseline", "native/subprocesses.out", "example.test/main.go:1.1,2.3 1 1", "example.test/kept.go:1.1,2.3 1 1")
	writeProfileFixture(t, "current", "cover-native/coverage.out", "example.test/main.go:2.1,3.3 1 0")
	if err := Collect(t.Context(), "current", "baseline", "profiles", "HEAD^", "example.test"); err != nil {
		t.Fatal(err)
	}
	writeProfileFixture(t, "profiles", "suite/vcs.out", "example.test/previous.go:1.1,2.3 1 1")
	writeProfileFixture(t, "nightly", "vcs.out", "example.test/main.go:1.1,2.3 1 1", "example.test/kept.go:1.1,2.3 1 1")
	if err := OverlayVCS(t.Context(), "nightly/vcs.out", "profiles", "HEAD^", "example.test"); err != nil {
		t.Fatal(err)
	}
	vcs, err := repofiles.Read(t, filepath.Join(dir, "profiles", "suite", "vcs.out"))
	if err != nil || string(vcs) != "mode: atomic\nexample.test/kept.go:1.1,2.3 1 1\n" {
		t.Errorf("nightly VCS profile = %q, %v", vcs, err)
	}
	if err := Merge(t.Context(), "profiles", "coverage.out"); err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, filepath.Join(dir, "coverage.out"))
	if err != nil {
		t.Fatal(err)
	}
	want := "mode: atomic\nexample.test/kept.go:1.1,2.3 1 1\nexample.test/main.go:2.1,3.3 1 0\n"
	if string(raw) != want {
		t.Errorf("coverage after a file change = %q, want %q", raw, want)
	}
}

func TestUnitRejectsMalformedAndConflictingProfiles(t *testing.T) {
	for _, contents := range []string{
		"mode: set\n",
		"mode: atomic\ninvalid\n",
		"mode: atomic\nmissing-location 1 1\n",
		"mode: atomic\nmain.go:1.1,1.3 -1 1\n",
		"mode: atomic\nmain.go:1.1,1.3 1 nope\n",
		"mode: atomic\nmain.go:1.1,1.3 1 1\nmain.go:1.1,1.3 2 1\n",
	} {
		if err := (profile{}).read(strings.NewReader(contents), nil); !errors.Is(err, errProfile) {
			t.Errorf("read %q: %v", contents, err)
		}
	}
	root := t.TempDir()
	if err := Merge(t.Context(), root, filepath.Join(root, "coverage.out")); !errors.Is(err, errProfile) {
		t.Errorf("merge an empty run: %v", err)
	}
	if err := Collect(t.Context(), root, "", root, "unknown-revision", "example.test"); err == nil {
		t.Error("collect accepted an unreadable baseline revision")
	}
	if err := collectWorkload(t.Context(), root, root, "cover-unit-linux"); !errors.Is(err, errProfile) {
		t.Errorf("collect missing unit coverage: %v", err)
	}
	if err := Collect(t.Context(), root, filepath.Join(root, "missing"), root, "", "example.test"); err == nil {
		t.Error("collect accepted a missing baseline directory")
	}
	if err := Collect(t.Context(), filepath.Join(root, "missing"), "", root, "", "example.test"); err == nil {
		t.Error("collect accepted a missing artifact directory")
	}
	if err := os.Mkdir(filepath.Join(root, "cover-unknown"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Collect(t.Context(), root, "", root, "", "example.test"); !errors.Is(err, errProfile) {
		t.Errorf("collect an unexpected artifact: %v", err)
	}
}

func TestUnitMergeReportsUnreadableProfilesAndCannotReplaceADirectory(t *testing.T) {
	root := t.TempDir()
	profiles := filepath.Join(root, "profiles")
	output := filepath.Join(profiles, "coverage.out")
	writeProfileFixture(t, profiles, "coverage.out", "old baseline with invalid coverage")
	writeProfileFixture(t, profiles, ".old/ignored.out", "corrupted profile from a previous merge")
	writeProfileFixture(t, profiles, "current.out", "example.test/one.go:1.1,2.3 1 1")
	if err := Merge(t.Context(), profiles, output); err != nil {
		t.Fatalf("merge skipped the existing output and hidden directory: %v", err)
	}
	if err := Merge(t.Context(), profiles, root); err == nil {
		t.Fatal("merge replaced the output directory with a profile")
	}
	if err := Merge(t.Context(), profiles, filepath.Join(output, "coverage.out")); err == nil {
		t.Fatal("merge created a directory inside a file")
	}
	writeProfileFixture(t, profiles, "current.out", "corrupt input")
	if err := Merge(t.Context(), profiles, output); !errors.Is(err, errProfile) {
		t.Errorf("merge corrupted input: %v", err)
	}
}

func TestUnitMergedCoverageMatchesFullRunForRetainedAndFreshBlocks(t *testing.T) {
	t.Chdir(repofiles.Root(t))
	root := t.TempDir()
	baseline := filepath.Join(root, "old")
	artifacts := filepath.Join(root, "current")
	merged := filepath.Join(root, "merged")
	full := filepath.Join(root, "full")

	const packagePath = "github.com/weaveplatform/infraweave/sample/"
	a := packagePath + "unchanged.go:2.1,2.4 1 "
	b := packagePath + "changed.go:4.1,4.4 1 "
	old := packagePath + "changed.go:3.1,3.4 1 "
	writeProfileFixture(t, baseline, "feature/core/features/authz/spaces.feature.out", a+"1", old+"1")
	writeProfileFixture(t, baseline, "feature/core/features/deleted.feature.out", a+"0", packagePath+"removed.go:1.1,2.3 1 1")
	writeProfileFixture(t, baseline, "suite/policies.out", old+"1")
	writeProfileFixture(t, artifacts, "cover-lab-policies/coverage.out", b+"1")
	writeProfileFixture(t, artifacts, "cover-unit-ubuntu-latest/coverage.out", a+"0", b+"0")

	if err := inherit(baseline, merged, map[string]bool{packagePath + "changed.go": true}); err != nil {
		t.Fatal(err)
	}
	for _, workload := range []string{"cover-unit-ubuntu-latest", "cover-lab-policies"} {
		if err := collectWorkload(t.Context(), filepath.Join(artifacts, workload), merged, workload); err != nil {
			t.Fatal(err)
		}
	}
	writeProfileFixture(t, full, "feature.out", a+"1")
	writeProfileFixture(t, full, "suite.out", b+"1")
	writeProfileFixture(t, full, "unit.out", a+"0", b+"0")
	run := func(input string) string {
		t.Helper()
		output := filepath.Join(t.TempDir(), "coverage.out")
		if err := Merge(t.Context(), input, output); err != nil {
			t.Fatal(err)
		}
		raw, err := repofiles.Read(t, output)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if got, want := run(merged), run(full); got != want {
		t.Errorf("merged coverage = %q, full coverage = %q", got, want)
	}
}

func writeProfileFixture(t *testing.T, root, name string, lines ...string) {
	t.Helper()
	file := filepath.Join(root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("mode: atomic\n"+strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}
