package runnerimage

import (
	"bytes"
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
)

// AcceptPromotion proves Promote against the real registry before main
// writes a release tag, with preview tags of its own run,
// preview-promotion-<run id>-<attempt>-<tag>: the candidates promote to
// exactly their tested digests, and promoting them again changes nothing;
// a proposal whose terraform image is one platform's manifest, without
// attestations, is refused; and so is one whose terraform image is
// another index, signed with the publisher's identity, whose tag already
// holds the tested digest. Neither refusal may move a preview tag or
// change the lock or the consumer pins. It runs only for main's
// publication of this repository, as getenv's GITHUB_REPOSITORY,
// GITHUB_REF, GITHUB_RUN_ID and GITHUB_RUN_ATTEMPT name it, and it leaves
// its preview tags in the registry.
func AcceptPromotion(ctx context.Context, t image.Tools, root, lock string, getenv func(string) string) error {
	ref := getenv("GITHUB_REF")
	if getenv("GITHUB_REPOSITORY") != trustedRepository || ref != trustedRef {
		return fmt.Errorf("%w: promotion acceptance is restricted to the trusted main publisher", ErrRunnerImage)
	}
	run, attempt := getenv("GITHUB_RUN_ID"), getenv("GITHUB_RUN_ATTEMPT")
	if !digits.MatchString(run) || !digits.MatchString(attempt) {
		return fmt.Errorf("%w: invalid workflow run identity", ErrRunnerImage)
	}
	prefix := "preview-promotion-" + run + "-" + attempt + "-"
	tested, err := ReadLock(lock)
	if err != nil {
		return err
	}
	if !slices.Equal(slices.Sorted(maps.Keys(tested.Images)), slices.Sorted(slices.Values(Kinds))) {
		return fmt.Errorf("%w: incomplete candidate catalogue", ErrRunnerImage)
	}
	for _, kind := range slices.Sorted(maps.Keys(tested.Images)) {
		if !pinnedPackage(kind).MatchString(tested.Images[kind].Reference) {
			return fmt.Errorf("%w: unexpected candidate package", ErrRunnerImage)
		}
	}
	proposal := prefixed(tested, prefix)
	expected := map[string]string{}
	for _, ke := range proposal.entries() {
		expected[Registry+ke.kind+":"+ke.entry.Tag] = digestOf(ke.entry.Reference)
	}
	dir, err := os.MkdirTemp("", "infraweave-ghcr-promotion-")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	a := acceptance{
		t: t, root: root, lock: lock, proposal: filepath.Join(dir, "proposal.json"),
		options: PromoteOptions{TagPrefix: prefix}, expected: expected,
	}
	if err := a.promoteTwice(ctx, proposal); err != nil {
		return err
	}

	incomplete := proposal.clone()
	terraform := incomplete.Images["terraform"]
	terraform.Reference = Registry + "terraform@" + terraform.Platforms["linux/amd64"]
	incomplete.Images["terraform"] = terraform
	if err := a.refused(ctx, incomplete, "both platforms"); err != nil {
		return err
	}

	conflict, err := a.conflictIndex(ctx, tested.Images["terraform"].Reference, run, attempt, ref)
	if err != nil {
		return err
	}
	conflicting := proposal.clone()
	terraform = conflicting.Images["terraform"]
	terraform.Reference = conflict
	conflicting.Images["terraform"] = terraform
	if err := a.refused(ctx, conflicting, "immutable tag already exists at another digest"); err != nil {
		return err
	}
	_, err = fmt.Fprintln(discardNil(t.Stdout), "Real GHCR incomplete-evidence and immutable-tag refusals left tags and pins unchanged")
	return wrapped(err)
}

// acceptance is one run of AcceptPromotion: where it writes each
// proposal, the prefix its tags carry, and the digest each of its tags
// must hold throughout.
type acceptance struct {
	t              image.Tools
	root, lock     string
	proposal       string
	options        PromoteOptions
	expected       map[string]string
	lockBytes      []byte
	consumerBefore []byte
}

// prefixed is l with every image's and release's tag prefixed.
func prefixed(l Lock, prefix string) Lock {
	out := l.clone()
	for kind, e := range out.Images {
		e.Tag = prefix + e.Tag
		out.Images[kind] = e
	}
	for i := range out.Releases {
		out.Releases[i].Tag = prefix + out.Releases[i].Tag
	}
	return out
}

// clone is a copy of l that shares no map or slice with it.
func (l Lock) clone() Lock {
	out := Lock{Schema: l.Schema, Images: map[string]Entry{}, Releases: make([]Entry, 0, len(l.Releases))}
	for kind, e := range l.Images {
		e.Platforms = maps.Clone(e.Platforms)
		out.Images[kind] = e
	}
	for _, e := range l.Releases {
		e.Platforms = maps.Clone(e.Platforms)
		out.Releases = append(out.Releases, e)
	}
	return out
}

// promoteTwice promotes proposal, checks every tag holds its tested
// digest, promotes it again and checks nothing moved. It records the
// lock's and the consumer pins' bytes, which no refusal may change.
func (a *acceptance) promoteTwice(ctx context.Context, proposal Lock) error {
	var err error
	if a.lockBytes, err = os.ReadFile(a.lock); err != nil {
		return fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	if a.consumerBefore, err = os.ReadFile(a.consumer()); err != nil {
		return fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	if err := image.WriteJSON(a.proposal, proposal); err != nil {
		return fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	for _, failure := range []string{"promotion did not copy the exact tested indexes", "identical promotion changed an immutable tag"} {
		if err := Promote(ctx, a.t, a.root, a.proposal, a.options); err != nil {
			return err
		}
		if err := a.unchanged(ctx, failure); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(discardNil(a.t.Stdout), "Real GHCR promotion and duplicate promotion preserved exact digests")
	return wrapped(err)
}

// consumer is the committed lock the consumer pins are generated from.
func (a *acceptance) consumer() string {
	return filepath.Join(a.root, filepath.FromSlash(Directory), lockFile)
}

// unchanged fails with failure unless every expected tag holds its
// tested digest.
func (a *acceptance) unchanged(ctx context.Context, failure string) error {
	for _, target := range slices.Sorted(maps.Keys(a.expected)) {
		digest, found, err := RegistryTag(ctx, a.t, target)
		if err != nil {
			return err
		}
		if !found || digest != a.expected[target] {
			return fmt.Errorf("%w: %s: %s is at %q; want %s", ErrRunnerImage, failure, target, digest, a.expected[target])
		}
	}
	return nil
}

// refused promotes document and requires a refusal naming reason, after
// which every tag holds its tested digest and neither the lock nor the
// consumer pins changed.
func (a *acceptance) refused(ctx context.Context, document Lock, reason string) error {
	if err := image.WriteJSON(a.proposal, document); err != nil {
		return fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	err := Promote(ctx, a.t, a.root, a.proposal, a.options)
	if err == nil {
		return fmt.Errorf("%w: invalid publication was promoted", ErrRunnerImage)
	}
	if !strings.Contains(err.Error(), reason) {
		return err
	}
	if _, err := fmt.Fprintln(discardNil(a.t.Stdout), "Expected promotion refusal:", err); err != nil {
		return wrapped(err)
	}
	const failure = "failed publication changed preview tags or consumer pins"
	if err := a.unchanged(ctx, failure); err != nil {
		return err
	}
	lockBytes, lockErr := os.ReadFile(a.lock)
	consumer, consumerErr := os.ReadFile(a.consumer())
	if lockErr != nil || consumerErr != nil || !bytes.Equal(lockBytes, a.lockBytes) || !bytes.Equal(consumer, a.consumerBefore) {
		return fmt.Errorf("%w: %s", ErrRunnerImage, failure)
	}
	return nil
}

// conflictIndex copies the tested terraform index to
// preview-conflict-<run>-<attempt> with an annotation, which gives it a
// digest of its own, signs it with the workflow's identity at ref and
// verifies that signature, and returns it pinned by digest: an index
// that carries every piece of evidence but whose tag is taken.
func (a *acceptance) conflictIndex(ctx context.Context, terraform, run, attempt, ref string) (string, error) {
	tag := Registry + "terraform:preview-conflict-" + run + "-" + attempt
	if err := runTool(ctx, a.t, writeBound, a.t.Docker, "buildx", "imagetools", "create", "--prefer-index=false",
		"--annotation", "index:io.infraweave.promotion-acceptance=conflict", "--tag", tag, terraform); err != nil {
		return "", err
	}
	digest, found, err := RegistryTag(ctx, a.t, tag)
	if err != nil {
		return "", err
	}
	if !found || digest == digestOf(terraform) {
		return "", fmt.Errorf("%w: conflict index must have a distinct digest", ErrRunnerImage)
	}
	conflict := Registry + "terraform@" + digest
	if err := runTool(ctx, a.t, writeBound, a.t.Cosign, "sign", "--yes", conflict); err != nil {
		return "", err
	}
	if err := runTool(ctx, a.t, writeBound, a.t.Cosign, "verify", "--certificate-identity", publisherIdentity+ref,
		"--certificate-oidc-issuer", oidcIssuer, conflict); err != nil {
		return "", err
	}
	return conflict, nil
}

// wrapped is err, a failed write to standard output, as ErrRunnerImage.
func wrapped(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrRunnerImage, err)
}
