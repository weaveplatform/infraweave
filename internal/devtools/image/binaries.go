package image

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Module is the Go module the binaries are built from; its buildinfo
// package takes the stamps.
const Module = "github.com/weaveplatform/infraweave"

// binariesBound is how long one go build may run when the settings name no
// bound.
const binariesBound = 20 * time.Minute

// BinariesSettings are what Binaries builds and where it puts it. The keys
// are the binaries command's flags.
type BinariesSettings struct {
	// Version is stamped as buildinfo.version.
	Version string `mapstructure:"version"`
	// Out is the directory to write, created when missing; relative to the
	// repository root or absolute.
	Out string `mapstructure:"out"`
	// Platforms are the platforms to build, in the order SHA256SUMS lists
	// them; empty is Platforms.
	Platforms []string `mapstructure:"platform"`
	// Cover builds with coverage instrumentation of every package of the
	// module, which the -cover bake targets take.
	Cover bool `mapstructure:"cover"`
	// Bound is how long each go build may run; zero is 20 minutes.
	Bound time.Duration `mapstructure:"bound"`
}

// check refuses settings that name no version or directory and platforms
// outside Platforms.
func (s BinariesSettings) check() error {
	if s.Version == "" || s.Out == "" {
		return fmt.Errorf("%w: --version and --out need a value", ErrImage)
	}
	for _, p := range s.Platforms {
		if !slices.Contains(Platforms, p) {
			return fmt.Errorf("%w: --platform %s is none of %s", ErrImage, p, strings.Join(Platforms, ", "))
		}
	}
	return nil
}

// Binaries builds the infraweave binary of each platform into s.Out as
// release builds are: static, trimmed, with the certified FIPS 140-3
// module, stamped with the version, the commit and the commit's time in
// UTC, so one commit builds the same bytes anywhere. It writes SHA256SUMS
// beside them, in the order of the platforms.
func Binaries(ctx context.Context, t Tools, s BinariesSettings) error {
	if err := s.check(); err != nil {
		return err
	}
	platforms := s.Platforms
	if len(platforms) == 0 {
		platforms = Platforms
	}
	bound := s.Bound
	if bound == 0 {
		bound = binariesBound
	}
	out := s.Out
	if !filepath.IsAbs(out) {
		out = filepath.Join(t.Root, out)
	}
	if err := os.MkdirAll(out, 0o750); err != nil {
		return fmt.Errorf("%w: %w", ErrImage, err)
	}
	raw, err := t.output(ctx, queryBound, t.Git, nil, "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	commit := strings.TrimSpace(string(raw))
	// The commit's time is formatted in the machine's zone unless TZ says
	// otherwise, and is stamped with a Z.
	raw, err = t.output(ctx, queryBound, t.Git, withEnv(t, "TZ=UTC"),
		"show", "-s", "--format=%cd", "--date=format-local:%Y-%m-%dT%H:%M:%SZ", commit)
	if err != nil {
		return err
	}
	built := strings.TrimSpace(string(raw))
	stamp := Module + "/internal/platform/buildinfo."
	ldflags := strings.Join([]string{
		"-s", "-w",
		"-X " + stamp + "version=" + s.Version,
		"-X " + stamp + "commit=" + commit,
		"-X " + stamp + "buildDate=" + built,
	}, " ")

	var sums strings.Builder
	for _, platform := range platforms {
		arch := platform[strings.Index(platform, "/")+1:]
		name := "infraweave-linux-" + arch
		args := []string{"build", "-trimpath"}
		if s.Cover {
			args = append(args, "-cover", "-covermode=atomic", "-coverpkg="+Module+"/...")
		}
		args = append(args, "-ldflags", ldflags, "-o", filepath.Join(out, name), "./cmd/infraweave")
		env := withEnv(t, "GOWORK=off", "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch, "GOFIPS140=certified", "TZ=UTC")
		if _, err := t.output(ctx, bound, t.Go, env, args...); err != nil {
			return fmt.Errorf("%w: build %s: %w", ErrImage, platform, err)
		}
		sum, err := fileSum(filepath.Join(out, name))
		if err != nil {
			return err
		}
		fmt.Fprintf(&sums, "%s  %s\n", sum, name)
	}
	if s.Cover {
		if err := coverTools(ctx, t, out, platforms, bound, &sums); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(out, Sums), []byte(sums.String()), 0o644); err != nil { //nolint:gosec // a checksum list read by whoever downloads the binaries
		return fmt.Errorf("%w: %w", ErrImage, err)
	}
	return nil
}

// CoverTool is the tool the -cover images alone hold, which moves their
// coverage out of a container that has no shell; a -cover build writes
// <CoverTool>-linux-<arch> beside the instrumented binaries.
const CoverTool = "infraweave-coverflush"

// coverTools builds CoverTool for each platform into out, without
// instrumentation, since its own coverage is no deployment's, and adds
// each to sums after the infraweave binaries, so the -cover images'
// recipes cover it.
func coverTools(ctx context.Context, t Tools, out string, platforms []string, bound time.Duration, sums *strings.Builder) error {
	for _, platform := range platforms {
		arch := platform[strings.Index(platform, "/")+1:]
		name := CoverTool + "-linux-" + arch
		args := []string{"build", "-trimpath", "-ldflags", "-s -w", "-o", filepath.Join(out, name), "./tools/" + CoverTool}
		env := withEnv(t, "GOWORK=off", "CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch, "TZ=UTC")
		if _, err := t.output(ctx, bound, t.Go, env, args...); err != nil {
			return fmt.Errorf("%w: build %s %s: %w", ErrImage, CoverTool, platform, err)
		}
		sum, err := fileSum(filepath.Join(out, name))
		if err != nil {
			return err
		}
		fmt.Fprintf(sums, "%s  %s\n", sum, name)
	}
	return nil
}

// fileSum is the hex SHA-256 of the file at path.
func fileSum(path string) (string, error) {
	b, err := os.ReadFile(path) //nolint:gosec // the binary just built
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrImage, err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// withEnv is the environment the commands inherit with extra after it, so
// extra wins.
func withEnv(t Tools, extra ...string) []string { return slices.Concat(t.environ(), extra) }
