package runnerimage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// The bounds of the publication's registry commands: an inspection only
// reads, while an anonymous pull, a tag copy or a signature may wait on a
// slow registry or transparency log.
const (
	inspectBound = 2 * time.Minute
	writeBound   = 10 * time.Minute
)

// The publisher the real-registry promotion canary runs for, the identity
// its conflict signature carries, and the issuer that identity's
// certificate names.
const (
	trustedRepository = "weaveplatform/infraweave"
	trustedRef        = "refs/heads/main"
	publisherIdentity = "https://github.com/" + trustedRepository + "/.github/workflows/runner-images.yml@"
	oidcIssuer        = "https://token.actions.githubusercontent.com"
)

// pinnedPackage is a runner image of kind pinned by its index digest in
// the repository Registry names for it.
func pinnedPackage(kind string) *regexp.Regexp {
	return regexp.MustCompile(`^` + regexp.QuoteMeta(Registry+kind) + `@sha256:[0-9a-f]{64}$`)
}

// digits is a workflow run's ID or attempt.
var digits = regexp.MustCompile(`^[0-9]+$`)

// Record writes the lock of the candidates whose images.json files are in
// directory, one <candidate id>.json each: each candidate of root's
// matrix with its pinned reference, release tag, platform digests, kind,
// version, root's recipe and the source revision HEAD names. A kind's
// default candidate goes to images, any other to releases in matrix
// order. It refuses an images.json whose runner-<kind> is not the kind's
// package pinned by digest, and an index without exactly both platforms.
func Record(ctx context.Context, t image.Tools, root, directory, output string) error {
	in, err := ReadInputs(root)
	if err != nil {
		return err
	}
	recipe, err := Recipe(root)
	if err != nil {
		return err
	}
	source, err := t.GitOutput(ctx, "rev-parse", "HEAD")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	lock := Lock{Schema: 1, Images: map[string]Entry{}, Releases: []Entry{}}
	for _, c := range in.Matrix() {
		im, err := image.ReadImages(filepath.Join(directory, c.ID+".json"))
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrRunnerImage, c.ID, err)
		}
		reference := im.Images[image.RunnerPrefix+c.Kind]
		if !pinnedPackage(c.Kind).MatchString(reference) {
			return fmt.Errorf("%w: %s: unexpected candidate package", ErrRunnerImage, c.ID)
		}
		platforms, err := image.PlatformDigests(ctx, t, reference)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrRunnerImage, c.ID, err)
		}
		entry := Entry{
			Reference: reference, Tag: c.Tag, Platforms: platforms, Kind: c.Kind, Version: c.Version,
			Recipe: recipe, Source: strings.TrimSpace(string(source)),
		}
		if c.ID == c.Kind {
			lock.Images[c.Kind] = entry
		} else {
			lock.Releases = append(lock.Releases, entry)
		}
	}
	if err := image.WriteJSON(output, lock); err != nil {
		return fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	return nil
}

// LockReusable reports whether every image the committed lock names was
// built from the current recipe, so main's publication promotes them
// again without building. Without a lock there is nothing to reuse.
func LockReusable(root string) (bool, error) {
	path := filepath.Join(root, filepath.FromSlash(Directory), lockFile)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	lock, err := ReadLock(path)
	if err != nil {
		return false, err
	}
	recipe, err := Recipe(root)
	if err != nil {
		return false, err
	}
	for _, entry := range lock.Images {
		if entry.Recipe != recipe {
			return false, nil
		}
	}
	return true, nil
}

// kindEntry is one image of a lock with the kind it is published as.
type kindEntry struct {
	kind  string
	entry Entry
}

// entries are the lock's images in sorted kind order, then its releases,
// the order every check and promotion keeps.
func (l Lock) entries() []kindEntry {
	out := make([]kindEntry, 0, len(l.Images)+len(l.Releases))
	for _, kind := range slices.Sorted(maps.Keys(l.Images)) {
		out = append(out, kindEntry{kind, l.Images[kind]})
	}
	for _, e := range l.Releases {
		out = append(out, kindEntry{e.Kind, e})
	}
	return out
}

// verified refuses e's image unless it has an SPDX SBOM and SLSA
// provenance of e's recipe and source for both platforms, and both
// platforms pull without credentials.
func verified(ctx context.Context, t image.Tools, e Entry) error {
	if err := image.Attestations(ctx, t, e.Reference, &image.Expected{Recipe: e.Recipe, Source: e.Source}); err != nil {
		return fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	for _, p := range image.Platforms {
		if err := image.AnonymousPull(ctx, t, e.Reference, p); err != nil {
			return fmt.Errorf("%w: %w", ErrRunnerImage, err)
		}
	}
	return nil
}

// VerifyCandidate refuses a lock any of whose images or releases lacks
// its attestations of the recorded recipe and source on both platforms,
// or does not pull anonymously on both.
func VerifyCandidate(ctx context.Context, t image.Tools, lock string) error {
	l, err := ReadLock(lock)
	if err != nil {
		return err
	}
	for _, ke := range l.entries() {
		if err := verified(ctx, t, ke.entry); err != nil {
			return err
		}
	}
	return nil
}

// RegistryTag is the index digest reference names in its registry, and
// whether it names one. Only a registry's answer that the tag or manifest
// does not exist reads as absence: a transport or authentication failure
// is an error, so it can never let a promotion overwrite a tag it could
// not see.
func RegistryTag(ctx context.Context, t image.Tools, reference string) (digest string, found bool, err error) {
	var stdout, stderr bytes.Buffer
	err = command.Run(ctx, t.Runner, command.Spec{
		Path: t.Docker, Args: []string{"buildx", "imagetools", "inspect", reference, "--format", "{{json .Manifest}}"},
		Dir: t.Root, Stdout: &stdout, Stderr: &stderr, Bound: inspectBound, Label: "docker buildx imagetools inspect",
	})
	if err != nil {
		lower := strings.ToLower(stderr.String())
		if exit := (*command.ExitError)(nil); errors.As(err, &exit) &&
			(strings.Contains(lower, "not found") || strings.Contains(lower, "manifest_unknown")) {
			return "", false, nil
		}
		return "", false, fmt.Errorf("%w: %s: %w%s", ErrRunnerImage, reference, err, lastLines(stderr.String()))
	}
	var manifest struct {
		Digest string `json:"digest"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &manifest); err != nil || manifest.Digest == "" {
		return "", false, fmt.Errorf("%w: %s: no manifest digest in %q", ErrRunnerImage, reference, stdout.String())
	}
	return manifest.Digest, true, nil
}

// runTool runs path with args in t.Root within bound, printing to
// t.Stdout and t.Stderr; a failure carries the end of its standard error.
func runTool(ctx context.Context, t image.Tools, bound time.Duration, path string, args ...string) error {
	var tail bytes.Buffer
	err := command.Run(ctx, t.Runner, command.Spec{
		Path: path, Args: args, Dir: t.Root, Stdout: discardNil(t.Stdout), Stderr: io.MultiWriter(discardNil(t.Stderr), &tail),
		Bound: bound, Label: filepath.Base(path) + " " + args[0], Progress: t.Progress, Where: t.Where,
	})
	if err != nil {
		return fmt.Errorf("%w: %s %s: %w%s", ErrRunnerImage, filepath.Base(path), strings.Join(args, " "), err, lastLines(tail.String()))
	}
	return nil
}

// PromoteOptions change what Promote approves: TagPrefix starts every
// approved tag, so the promotion canary approves only its own preview
// tags.
type PromoteOptions struct{ TagPrefix string }

// Promote copies each verified index of the lock to its readable release
// tag, <Registry><kind>:<tag>, without rebuilding it. Every image is
// checked before any tag is written, so a refusal leaves no release half
// tagged: its recipe must be root's and its tag one of root's matrix
// (after o.TagPrefix); its attestations must record that recipe and its
// source on both platforms, which pull anonymously; and its tag must not
// exist at another digest, since a released tag is immutable. A tag
// already at the image's digest is copied again, which changes nothing.
func Promote(ctx context.Context, t image.Tools, root, lock string, o PromoteOptions) error {
	l, err := ReadLock(lock)
	if err != nil {
		return err
	}
	in, err := ReadInputs(root)
	if err != nil {
		return err
	}
	recipe, err := Recipe(root)
	if err != nil {
		return err
	}
	allowed := map[[2]string]bool{}
	for _, c := range in.Matrix() {
		allowed[[2]string{c.Kind, o.TagPrefix + c.Tag}] = true
	}
	entries := l.entries()
	for _, ke := range entries {
		if ke.entry.Recipe != recipe || !allowed[[2]string{ke.kind, ke.entry.Tag}] {
			return fmt.Errorf("%w: %s: unapproved recipe/tag", ErrRunnerImage, ke.kind)
		}
		if err := verified(ctx, t, ke.entry); err != nil {
			return err
		}
		target := Registry + ke.kind + ":" + ke.entry.Tag
		existing, found, err := RegistryTag(ctx, t, target)
		if err != nil {
			return err
		}
		if found && existing != digestOf(ke.entry.Reference) {
			return fmt.Errorf("%w: immutable tag already exists at another digest: %s", ErrRunnerImage, target)
		}
	}
	for _, ke := range entries {
		if err := runTool(ctx, t, writeBound, t.Docker, "buildx", "imagetools", "create", "--prefer-index=false",
			"--tag", Registry+ke.kind+":"+ke.entry.Tag, ke.entry.Reference); err != nil {
			return err
		}
	}
	return nil
}

// digestOf is the digest a reference pinned by digest names.
func digestOf(reference string) string {
	_, digest, _ := strings.Cut(reference, "@")
	return digest
}
