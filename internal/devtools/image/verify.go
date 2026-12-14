package image

import (
	"context"
	"fmt"
	"strings"
)

// VerifySettings name the pushed image Verify checks. The keys are the
// verify command's flags.
type VerifySettings struct {
	// Target is the bake target the image was built from: server, worker
	// or either one's -cover build.
	Target string `mapstructure:"-"`
	// Reference is the pushed image, pinned by its index digest.
	Reference string `mapstructure:"-"`
	// Binaries is the directory of the binaries the image holds and their
	// SHA256SUMS; relative to the repository root or absolute.
	Binaries string `mapstructure:"binaries"`
	// Revision is the commit the image was built from; empty is the
	// repository's HEAD.
	Revision string `mapstructure:"revision"`
}

// Verify checks a pushed image as a deployment receives it: the index
// holds exactly Platforms, each with an SPDX SBOM and SLSA provenance that
// records this target's recipe and the revision, and each platform pulls
// without credentials.
func Verify(ctx context.Context, t Tools, s VerifySettings) error {
	if s.Reference == "" || s.Binaries == "" {
		return fmt.Errorf("%w: verify needs a reference and --binaries", ErrImage)
	}
	if _, err := ContractOf(s.Target); err != nil {
		return err
	}
	if _, err := PlatformDigests(ctx, t, s.Reference); err != nil {
		return err
	}
	recipe, err := TargetRecipe(t.Root, s.Target, s.Binaries)
	if err != nil {
		return err
	}
	source, err := revisionOr(ctx, t, s.Revision)
	if err != nil {
		return err
	}
	if err := Attestations(ctx, t, s.Reference, &Expected{Recipe: recipe, Source: source}); err != nil {
		return err
	}
	for _, p := range Platforms {
		if err := AnonymousPull(ctx, t, s.Reference, p); err != nil {
			return err
		}
	}
	return nil
}

// revisionOr is revision, or the repository's HEAD when it is empty.
func revisionOr(ctx context.Context, t Tools, revision string) (string, error) {
	if revision != "" {
		return revision, nil
	}
	out, err := t.GitOutput(ctx, "rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
