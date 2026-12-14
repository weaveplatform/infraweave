package runnerimage

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// pushed is one index the fake registry holds: each platform's manifest
// digest and the recipe and source its provenance records.
type pushed struct {
	platforms      map[string]string
	recipe, source string
}

// fakeRegistry stands in for git, docker and cosign against one registry:
// it holds indexes by digest and tags by reference, answers imagetools
// inspect, create and anonymous pulls from them, and records every
// command in order.
type fakeRegistry struct {
	t      *testing.T
	mu     sync.Mutex
	source string
	// indexes are the multi-platform indexes by digest; a platform's
	// manifest digest resolves to an image without attestations.
	indexes map[string]pushed
	tags    map[string]string
	calls   []string
	// fail answers a command whose line contains a key with the value's
	// standard error and exit status 1.
	fail map[string]string
	// hooks run, after the command is recorded, for a command whose line
	// contains their key.
	hooks map[string]func(*fakeRegistry)
	// ignoreAnnotation makes an annotated copy keep its source's digest,
	// and dropCreates makes every copy land nowhere.
	ignoreAnnotation, dropCreates bool
}

func newFakeRegistry(t *testing.T) *fakeRegistry {
	t.Helper()
	return &fakeRegistry{
		t: t, source: strings.Repeat("c", 40), indexes: map[string]pushed{}, tags: map[string]string{}, fail: map[string]string{}, hooks: map[string]func(*fakeRegistry){},
	}
}

// hexOf is a digest made of name.
func hexOf(name string) string {
	sum := sha256.Sum256([]byte(name))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// push adds an index of kind built from recipe at the fake's source and
// returns its reference pinned by digest.
func (f *fakeRegistry) push(kind, name, recipe string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	digest := hexOf(name)
	f.indexes[digest] = pushed{
		platforms: map[string]string{"linux/amd64": hexOf(name + "/amd64"), "linux/arm64": hexOf(name + "/arm64")},
		recipe:    recipe, source: f.source,
	}
	return Registry + kind + "@" + digest
}

func (f *fakeRegistry) tools(root string, stdout io.Writer) image.Tools {
	return image.Tools{Root: root, Runner: f, Docker: "docker", Git: "git", Cosign: "cosign", Stdout: stdout, Stderr: io.Discard}
}

// lines are the commands the fake ran, each joined by spaces, with an
// anonymous pull's temporary configuration directory as CONFIG.
func (f *fakeRegistry) lines() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// resolve is the digest reference names, by digest or by tag, and
// whether the registry holds it.
func (f *fakeRegistry) resolve(reference string) (string, bool) {
	if _, digest, ok := strings.Cut(reference, "@"); ok {
		if _, held := f.indexes[digest]; held {
			return digest, true
		}
		for _, p := range f.indexes {
			for _, d := range p.platforms {
				if d == digest {
					return digest, true
				}
			}
		}
		return "", false
	}
	digest, ok := f.tags[reference]
	return digest, ok
}

func (f *fakeRegistry) Start(s command.Spec) (command.Process, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	args := slices.Clone(s.Args)
	if len(args) > 1 && args[0] == "--config" {
		args[1] = "CONFIG"
	}
	line := strings.Join(append([]string{filepath.Base(s.Path)}, args...), " ")
	f.calls = append(f.calls, line)
	for key, hook := range f.hooks {
		if strings.Contains(line, key) {
			hook(f)
		}
	}
	stdout, stderr := orDiscard(s.Stdout), orDiscard(s.Stderr)
	for key, message := range f.fail {
		if strings.Contains(line, key) {
			_, _ = io.WriteString(stderr, message)
			return exited(&command.ExitError{Code: 1}), nil
		}
	}
	return exited(f.answer(filepath.Base(s.Path), args, stdout, stderr)), nil
}

// notFound is what the registry answers for a reference it does not hold.
func notFound(stderr io.Writer, reference string) error {
	_, _ = fmt.Fprintf(stderr, "ERROR: %s: not found\n", reference)
	return &command.ExitError{Code: 1}
}

func (f *fakeRegistry) answer(tool string, args []string, stdout, stderr io.Writer) error {
	switch {
	case tool == "git" && slices.Equal(args, []string{"rev-parse", "HEAD"}):
		_, _ = io.WriteString(stdout, f.source+"\n")
		return nil
	case tool == "cosign":
		return nil
	case tool == "docker" && len(args) == 6 && args[0] == "--config" && args[2] == "pull":
		digest, ok := f.resolve(args[5])
		if p, multi := f.indexes[digest]; !ok || !multi || p.platforms[args[4]] == "" {
			return notFound(stderr, args[5])
		}
		return nil
	case tool == "docker" && len(args) > 3 && args[1] == "imagetools" && args[2] == "inspect":
		return f.inspect(args[3], args[4:], stdout, stderr)
	case tool == "docker" && len(args) > 3 && args[1] == "imagetools" && args[2] == "create":
		return f.create(args[3:], stderr)
	}
	f.t.Errorf("unexpected command %s %v", tool, args)
	return &command.ExitError{Code: 2}
}

func (f *fakeRegistry) inspect(reference string, flags []string, stdout, stderr io.Writer) error {
	digest, ok := f.resolve(reference)
	if !ok {
		return notFound(stderr, reference)
	}
	p, multi := f.indexes[digest]
	write := func(v any) error {
		return json.NewEncoder(stdout).Encode(v)
	}
	switch strings.Join(flags, " ") {
	case "--raw":
		manifests := []map[string]any{}
		for _, platform := range slices.Sorted(maps.Keys(p.platforms)) {
			goos, arch, _ := strings.Cut(platform, "/")
			manifests = append(manifests,
				map[string]any{"digest": p.platforms[platform], "platform": map[string]string{"os": goos, "architecture": arch}},
				map[string]any{"digest": hexOf(digest + platform), "platform": map[string]string{"os": "unknown", "architecture": "unknown"}})
		}
		return write(map[string]any{"mediaType": "application/vnd.oci.image.index.v1+json", "manifests": manifests})
	case "--format {{json .Manifest}}":
		return write(map[string]string{"digest": digest})
	case "--format {{json .SBOM}}":
		documents := map[string]any{}
		if multi {
			for platform := range p.platforms {
				documents[platform] = map[string]any{"SPDX": map[string]string{"spdxVersion": "SPDX-2.3", "SPDXID": "SPDXRef-DOCUMENT"}}
			}
		}
		return write(documents)
	case "--format {{json .Provenance}}":
		documents := map[string]any{}
		if multi {
			for platform := range p.platforms {
				documents[platform] = map[string]any{"SLSA": map[string]any{
					"buildDefinition": map[string]any{"externalParameters": map[string]any{"request": map[string]any{"args": map[string]string{
						"label:io.infraweave.recipe": p.recipe, "label:org.opencontainers.image.revision": p.source,
					}}}},
					"runDetails": map[string]any{"builder": map[string]string{"id": "buildkit"}},
				}}
			}
		}
		return write(documents)
	}
	f.t.Errorf("unexpected inspect flags %v", flags)
	return &command.ExitError{Code: 2}
}

// create copies the source index to the tag, as imagetools create does: an
// annotation makes a new index of its own digest, and a plain copy keeps
// the source's digest.
func (f *fakeRegistry) create(args []string, stderr io.Writer) error {
	var tag, annotation string
	for i := 0; i < len(args)-1; i++ {
		switch args[i] {
		case "--tag":
			tag = args[i+1]
		case "--annotation":
			annotation = args[i+1]
		}
	}
	source := args[len(args)-1]
	digest, ok := f.resolve(source)
	if !ok {
		return notFound(stderr, source)
	}
	if f.dropCreates {
		return nil
	}
	if annotation != "" && !f.ignoreAnnotation {
		copied := hexOf(digest + annotation)
		f.indexes[copied] = f.indexes[digest]
		digest = copied
	}
	f.tags[tag] = digest
	return nil
}
