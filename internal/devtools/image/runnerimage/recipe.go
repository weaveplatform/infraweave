package runnerimage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
)

// included reports whether rel, a slash-separated path below Directory,
// is part of the recipe. The lock, the upstream record and the notes are
// what a build produces or describes, so changing them rebuilds nothing.
func included(rel string) bool {
	parts := strings.Split(rel, "/")
	if slices.Contains(parts, "__pycache__") {
		return false
	}
	switch path.Base(rel) {
	case "versions.json", "contract.sh":
		return true
	}
	return slices.Contains(parts, "tests") ||
		slices.ContainsFunc(parts, func(p string) bool { return strings.HasPrefix(p, "runner-") })
}

// byComponents orders slash-separated paths component by component, so
// runner-a/Dockerfile precedes runner-a-b/Dockerfile, which a comparison
// of whole strings reverses ('-' sorts before '/'). The published images'
// io.infraweave.recipe labels were computed in this order.
func byComponents(a, b string) int {
	return slices.Compare(strings.Split(a, "/"), strings.Split(b, "/"))
}

// bakeRecord names the record of the bake file's runner blocks, which
// follows the files'.
const bakeRecord = "docker-bake.hcl"

// digest is the recipe of files, keyed by their paths below Directory,
// and of the bake file's runner blocks: the SHA-256 of each path, a zero
// byte, its content and a zero byte, in component order, then of
// bakeRecord, a zero byte, the blocks and a zero byte, as lowercase hex.
func digest(files map[string][]byte, blocks []byte) string {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.SortFunc(names, byComponents)
	h := sha256.New()
	for _, name := range names {
		write(h, []byte(name), files[name])
	}
	write(h, []byte(bakeRecord), blocks)
	return hex.EncodeToString(h.Sum(nil))
}

func write(h hash.Hash, name, content []byte) {
	h.Write(name)
	h.Write([]byte{0})
	h.Write(content)
	h.Write([]byte{0})
}

// runnerBlocks are the bytes of each top-level target block of the bake
// file src whose first label is _runner or starts with runner, in file
// order, each followed by a newline. Only these blocks build a runner
// image, so a change to the server's or worker's targets, or to a
// variable, publishes no runner. The file is parsed, not evaluated, so
// the recipe needs neither Docker nor the variables' values. An absent
// file, empty src, has none.
func runnerBlocks(src []byte) ([]byte, error) {
	file, diags := hclsyntax.ParseConfig(src, image.BakeFile, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, fmt.Errorf("%w: %w", ErrRunnerImage, diags)
	}
	body := file.Body.(*hclsyntax.Body) //nolint:forcetypeassert // hclsyntax always parses to its own body
	var out []byte
	for _, b := range body.Blocks {
		if b.Type != "target" || len(b.Labels) == 0 ||
			(b.Labels[0] != "_runner" && !strings.HasPrefix(b.Labels[0], "runner")) {
			continue
		}
		out = append(out, src[b.TypeRange.Start.Byte:b.CloseBraceRange.End.Byte]...)
		out = append(out, '\n')
	}
	return out, nil
}

// Recipe is the hash of what builds the runner images under root: every
// regular file below deploy/images named versions.json or contract.sh, or
// below a runner-* or tests directory, outside __pycache__, and the
// runner blocks of deploy/docker-bake.hcl. The io.infraweave.recipe label
// of each published runner image carries it, and a change to it needs a
// new revision.
func Recipe(root string) (string, error) {
	base := filepath.Join(root, filepath.FromSlash(Directory))
	files := map[string][]byte{}
	err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(base, p)
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		rel = filepath.ToSlash(rel)
		if !included(rel) {
			return nil
		}
		content, err := os.ReadFile(p) //nolint:gosec // a file below the repository's deploy/images
		if err != nil {
			return fmt.Errorf("%s: %w", p, err)
		}
		files[rel] = content
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("%w: recipe: %w", ErrRunnerImage, err)
	}
	src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(image.BakeFile))) //nolint:gosec // the repository's bake file
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%w: recipe: %w", ErrRunnerImage, err)
	}
	blocks, err := runnerBlocks(src)
	if err != nil {
		return "", err
	}
	return digest(files, blocks), nil
}

// RecipeAt is Recipe of the tree at a Git revision of the repository
// t.Root holds; a revision without the bake file has no runner blocks.
func RecipeAt(ctx context.Context, t image.Tools, revision string) (string, error) {
	out, err := t.GitOutput(ctx, "ls-tree", "-r", "-z", "--name-only", revision, Directory, image.BakeFile)
	if err != nil {
		return "", fmt.Errorf("%w: recipe at %s: %w", ErrRunnerImage, revision, err)
	}
	files := map[string][]byte{}
	var src []byte
	for name := range strings.SplitSeq(strings.TrimSuffix(string(out), "\x00"), "\x00") {
		rel, ok := strings.CutPrefix(name, Directory+"/")
		if name != image.BakeFile && (!ok || !included(rel)) {
			continue
		}
		content, err := t.GitOutput(ctx, "show", revision+":"+name)
		if err != nil {
			return "", fmt.Errorf("%w: recipe at %s: %w", ErrRunnerImage, revision, err)
		}
		if name == image.BakeFile {
			src = content
			continue
		}
		files[rel] = content
	}
	blocks, err := runnerBlocks(src)
	if err != nil {
		return "", err
	}
	return digest(files, blocks), nil
}

// ValidateRevision refuses a recipe that differs from base's while
// versions.json's revision does not advance past base's: every tag ends in
// the revision, and a published tag is immutable. A base without
// images.lock.json has published nothing and is accepted.
func ValidateRevision(ctx context.Context, t image.Tools, base string) error {
	if _, err := t.GitOutput(ctx, "show", base+":"+Directory+"/images.lock.json"); err != nil {
		return nil //nolint:nilerr // a base without a lock published no image whose tag could be reused
	}
	before, err := RecipeAt(ctx, t, base)
	if err != nil {
		return err
	}
	now, err := Recipe(t.Root)
	if err != nil {
		return err
	}
	if before == now {
		return nil
	}
	raw, err := t.GitOutput(ctx, "show", base+":"+Directory+"/versions.json")
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	var previous struct {
		Revision int `json:"revision"`
	}
	if err := json.NewDecoder(bytes.NewReader(raw)).Decode(&previous); err != nil {
		return fmt.Errorf("%w: versions.json at %s: %w", ErrRunnerImage, base, err)
	}
	in, err := ReadInputs(t.Root)
	if err != nil {
		return err
	}
	if in.Revision <= previous.Revision {
		return fmt.Errorf("%w: a changed recipe must advance versions.json revision; released tags are immutable", ErrRunnerImage)
	}
	return nil
}
