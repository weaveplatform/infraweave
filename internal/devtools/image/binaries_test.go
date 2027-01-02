package image

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

func sumOf(arch string) string {
	s := sha256.Sum256(builtBytes(arch))
	return hex.EncodeToString(s[:])
}

func binariesIn(t *testing.T, f *fixture, s BinariesSettings) error {
	t.Helper()
	if s.Version == "" {
		s.Version = "1.2.3"
	}
	if s.Out == "" {
		s.Out = "out"
	}
	return Binaries(t.Context(), f.t, s)
}

func TestUnitBinariesBuildEachPlatformStaticTrimmedCertifiedAndStamped(t *testing.T) {
	f := newFixture(t)
	if err := binariesIn(t, f, BinariesSettings{}); err != nil {
		t.Fatal(err)
	}
	builds := f.h.ran("go build")
	if len(builds) != 2 {
		t.Fatalf("built %d times: %v", len(builds), f.h.calls)
	}
	stamp := "-s -w -X " + Module + "/internal/platform/buildinfo.version=1.2.3" +
		" -X " + Module + "/internal/platform/buildinfo.commit=" + revision +
		" -X " + Module + "/internal/platform/buildinfo.buildDate=" + commitTime
	for i, arch := range []string{"amd64", "arm64"} {
		want := []string{"build", "-trimpath", "-ldflags", stamp, "-o", filepath.Join(f.root, "out", "infraweave-linux-"+arch), "./cmd/infraweave"}
		if !slices.Equal(builds[i].args, want) {
			t.Errorf("%s args = %q, want %q", arch, builds[i].args, want)
		}
		env := builds[i].env
		tail := []string{"GOWORK=off", "CGO_ENABLED=0", "GOOS=linux", "GOARCH=" + arch, "GOFIPS140=certified", "TZ=UTC"}
		if !slices.Equal(env[len(env)-6:], tail) {
			t.Errorf("%s env ends %q, want %q", arch, env[len(env)-6:], tail)
		}
		if env[0] != "PATH=/bin" {
			t.Errorf("%s env drops the inherited environment: %q", arch, env)
		}
	}
}

func TestUnitBinariesWriteTheSumsInPlatformOrder(t *testing.T) {
	f := newFixture(t)
	if err := binariesIn(t, f, BinariesSettings{}); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(f.root, "out", Sums)) //nolint:forbidigo // a file the test just wrote to its own temporary directory
	if err != nil {
		t.Fatal(err)
	}
	want := sumOf("amd64") + "  infraweave-linux-amd64\n" + sumOf("arm64") + "  infraweave-linux-arm64\n"
	if string(got) != want {
		t.Errorf("SHA256SUMS = %q, want %q", got, want)
	}
	// Windows keeps no Unix permission bits: it reports 0666 for any writable file.
	if info, err := os.Stat(filepath.Join(f.root, "out", Sums)); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o644 {
		t.Errorf("SHA256SUMS mode = %v, %v", info, err)
	}
}

func TestUnitBinariesStampTheCommitsTimeInUTC(t *testing.T) {
	f := newFixture(t)
	if err := binariesIn(t, f, BinariesSettings{}); err != nil {
		t.Fatal(err)
	}
	shows := f.h.ran("git show")
	if len(shows) != 1 {
		t.Fatalf("git show ran %d times", len(shows))
	}
	if env := shows[0].env; env[len(env)-1] != "TZ=UTC" {
		t.Errorf("git show env ends %q", env[len(env)-1])
	}
	if want := []string{"show", "-s", "--format=%cd", "--date=format-local:%Y-%m-%dT%H:%M:%SZ", revision}; !slices.Equal(shows[0].args, want) {
		t.Errorf("git show args = %q, want %q", shows[0].args, want)
	}
	if !strings.Contains(strings.Join(f.h.ran("go build")[0].args, " "), "buildinfo.buildDate="+commitTime) {
		t.Error("the build does not stamp the commit's time")
	}
}

func TestUnitCoverBinariesInstrumentEveryPackageOfTheModule(t *testing.T) {
	for _, cover := range []bool{true, false} {
		f := newFixture(t)
		if err := binariesIn(t, f, BinariesSettings{Cover: cover}); err != nil {
			t.Fatal(err)
		}
		for _, c := range f.h.ran("go build") {
			if c.args[len(c.args)-1] != "./cmd/infraweave" {
				continue
			}
			for _, flag := range []string{"-cover", "-covermode=atomic", "-coverpkg=github.com/weaveplatform/infraweave/..."} {
				if slices.Contains(c.args, flag) != cover {
					t.Errorf("cover=%v: %s present = %v in %q", cover, flag, !cover, c.args)
				}
			}
			if !strings.HasPrefix(c.args[slices.Index(c.args, "-ldflags")+1], "-s -w -X") {
				t.Errorf("cover=%v drops the stamps: %q", cover, c.args)
			}
		}
	}
}

func TestUnitBinariesBuildOnlyTheNamedPlatform(t *testing.T) {
	f := newFixture(t)
	if err := binariesIn(t, f, BinariesSettings{Platforms: []string{"linux/arm64"}, Out: filepath.Join(t.TempDir(), "abs")}); err != nil {
		t.Fatal(err)
	}
	if n := len(f.h.ran("go build")); n != 1 {
		t.Fatalf("built %d times", n)
	}
	if got := environment(f.h.ran("go build")[0].env)["GOARCH"]; got != "arm64" {
		t.Errorf("GOARCH = %s", got)
	}
}

func TestUnitBinariesRefuseAnUnknownPlatform(t *testing.T) {
	f := newFixture(t)
	err := binariesIn(t, f, BinariesSettings{Platforms: []string{"linux/amd64", "darwin/arm64"}})
	if !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), "darwin/arm64") {
		t.Fatalf("err = %v", err)
	}
	if len(f.h.calls) != 0 {
		t.Errorf("ran %v before refusing", f.h.calls)
	}
}

func TestUnitBinariesFailNamingThePlatform(t *testing.T) {
	f := newFixture(t)
	f.h.fail = "go build"
	err := binariesIn(t, f, BinariesSettings{})
	if !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), "linux/amd64") || !strings.Contains(err.Error(), "the fake failed") {
		t.Fatalf("err = %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(f.root, "out", Sums)); statErr == nil {
		t.Error("wrote SHA256SUMS after a failed build")
	}
}

func TestUnitBinariesRequireAVersionAndAnOutputDirectory(t *testing.T) {
	f := newFixture(t)
	for _, s := range []BinariesSettings{{Out: "out"}, {Version: "1"}} {
		if err := Binaries(t.Context(), f.t, s); !errors.Is(err, ErrImage) {
			t.Errorf("%+v: err = %v", s, err)
		}
	}
}

func TestUnitBinariesStopWhenGitFails(t *testing.T) {
	for _, verb := range []string{"git rev-parse", "git show"} {
		f := newFixture(t)
		f.h.fail = verb
		if err := binariesIn(t, f, BinariesSettings{}); !errors.Is(err, ErrImage) || !strings.Contains(err.Error(), verb) {
			t.Errorf("%s: err = %v", verb, err)
		}
	}
}

func TestUnitBinariesFailWhenTheDirectoryCannotBeMade(t *testing.T) {
	f := newFixture(t)
	if err := os.WriteFile(filepath.Join(f.root, "out"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := binariesIn(t, f, BinariesSettings{}); !errors.Is(err, ErrImage) {
		t.Errorf("err = %v", err)
	}
}

func TestUnitCoverBinariesAddTheCoverageToolUninstrumented(t *testing.T) {
	f := newFixture(t)
	if err := binariesIn(t, f, BinariesSettings{Cover: true}); err != nil {
		t.Fatal(err)
	}
	var tools []call
	for _, c := range f.h.ran("go build") {
		if c.args[len(c.args)-1] == "./tools/"+CoverTool {
			tools = append(tools, c)
		}
	}
	if len(tools) != 2 {
		t.Fatalf("built the coverage tool %d times: %v", len(tools), f.h.calls)
	}
	for i, arch := range []string{"amd64", "arm64"} {
		want := []string{"build", "-trimpath", "-ldflags", "-s -w", "-o", filepath.Join(f.root, "out", CoverTool+"-linux-"+arch), "./tools/" + CoverTool}
		if !slices.Equal(tools[i].args, want) || environment(tools[i].env)["GOARCH"] != arch {
			t.Errorf("%s args = %q, want %q", arch, tools[i].args, want)
		}
	}
	got, err := os.ReadFile(filepath.Join(f.root, "out", Sums)) //nolint:forbidigo // a file the test just wrote to its own temporary directory
	if err != nil {
		t.Fatal(err)
	}
	want := sumOf("amd64") + "  infraweave-linux-amd64\n" + sumOf("arm64") + "  infraweave-linux-arm64\n" +
		sumOf("amd64") + "  " + CoverTool + "-linux-amd64\n" + sumOf("arm64") + "  " + CoverTool + "-linux-arm64\n"
	if string(got) != want {
		t.Errorf("SHA256SUMS = %q, want %q", got, want)
	}
	sums, err := BinarySums(filepath.Join(f.root, "out"))
	if err != nil || len(sums) != 2 || sums["linux/arm64"] != "sha256:"+sumOf("arm64") {
		t.Errorf("BinarySums of a -cover build = %v, %v", sums, err)
	}
	release := newFixture(t)
	if err := binariesIn(t, release, BinariesSettings{}); err != nil {
		t.Fatal(err)
	}
	for _, c := range release.h.ran("go build") {
		if c.args[len(c.args)-1] != "./cmd/infraweave" {
			t.Errorf("a release build built %q", c.args)
		}
	}
}

func TestUnitOnlyCoverImagesHoldTheCoverageTool(t *testing.T) {
	for _, dockerfile := range []string{ServerDockerfile, WorkerDockerfile} {
		raw, err := repofiles.Read(t, dockerfile)
		if err != nil {
			t.Fatal(err)
		}
		stage := ""
		copies := map[string]int{}
		for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
			fields := strings.Fields(line)
			switch {
			case len(fields) >= 4 && strings.EqualFold(fields[0], "FROM") && strings.EqualFold(fields[2], "AS"):
				stage = fields[3]
			case len(fields) > 0 && strings.EqualFold(fields[0], "COPY") && strings.Contains(line, CoverTool):
				copies[stage]++
				if !strings.HasSuffix(line, " /usr/local/bin/"+CoverTool) || !strings.Contains(line, CoverTool+"-linux-${TARGETARCH}") {
					t.Errorf("%s copies the tool as %q", dockerfile, line)
				}
			}
		}
		if len(copies) != 1 || copies["cover"] != 1 {
			t.Errorf("%s copies %s in the stages %v; want the cover stage alone, once", dockerfile, CoverTool, copies)
		}
	}
}
