package image

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// The signing identities of the two publishing workflows on main, which
// a consumer passes to cosign verify, and the issuer of their OIDC tokens.
const (
	Issuer       = "https://token.actions.githubusercontent.com"
	WorkerSigner = "https://github.com/weaveplatform/infraweave/.github/workflows/worker-artifacts.yml@refs/heads/main"
	ServerSigner = "https://github.com/weaveplatform/infraweave/.github/workflows/server-image.yml@refs/heads/main"
)

// MainRef is the ref releases and main's previews are signed at.
const MainRef = "refs/heads/main"

// workflows is where the publishing workflows live; a certificate names
// one of them at the ref of the run that signed.
const workflows = "https://github.com/weaveplatform/infraweave/.github/workflows/"

// cloudRunRef is a cloud-run branch, the only ref besides main a
// publication runs on.
var cloudRunRef = regexp.MustCompile(`^refs/heads/cloud-run/[^/].*$`)

// SignerAt is the certificate identity of a publication by workflow, a
// file name under .github/workflows, in a run on ref. It refuses a ref
// that is neither main nor a cloud-run branch.
func SignerAt(workflow, ref string) (string, error) {
	if ref != MainRef && !cloudRunRef.MatchString(ref) {
		return "", fmt.Errorf("%w: the signing ref must be main or a cloud-run branch: %s", ErrImage, ref)
	}
	return workflows + workflow + "@" + ref, nil
}

// signerRef is ref, or MainRef for the empty ref.
func signerRef(ref string) string {
	if ref == "" {
		return MainRef
	}
	return ref
}

// RunnerLock is the lock of the published runner images, relative to the
// repository root, whose pins a release's server runs.
const RunnerLock = "deploy/images/images.lock.json"

// ManifestSchema is the schema of worker-artifacts.json and
// server-image.json.
const ManifestSchema = 1

// fips is what both documents record of the binaries' FIPS 140-3 build:
// the certified module, on by default.
func fips() map[string]any {
	return map[string]any{"build": "GOFIPS140=certified", "default_mode": "on"}
}

// BinarySums are the SHA-256 of the binaries in the directory binaries,
// read from its SHA256SUMS, by platform: linux/<arch> → sha256:<hex>.
func BinarySums(binaries string) (map[string]string, error) {
	path := filepath.Join(binaries, Sums)
	raw, err := os.ReadFile(path) //nolint:gosec // the binaries directory the caller names
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImage, err)
	}
	sums := map[string]string{}
	lines := bufio.NewScanner(bytes.NewReader(raw))
	for lines.Scan() {
		fields := strings.Fields(lines.Text())
		// A -cover build also lists the coverage tool, which is no platform's
		// infraweave binary.
		if len(fields) == 2 && strings.HasPrefix(fields[1], CoverTool+"-linux-") {
			continue
		}
		i := 0
		if len(fields) == 2 {
			i = strings.LastIndex(fields[1], "-")
		}
		if len(fields) != 2 || i < 0 {
			return nil, fmt.Errorf("%w: %s: %q is no <sha256>  infraweave-linux-<arch> line", ErrImage, path, lines.Text())
		}
		sums["linux/"+fields[1][i+1:]] = "sha256:" + fields[0]
	}
	return sums, nil
}

// RunnerReferences are the pinned references of the runner images in the
// lock at path, by kind.
func RunnerReferences(path string) (map[string]string, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // the runner lock the caller names
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImage, err)
	}
	var lock struct {
		Images map[string]struct {
			Reference string `json:"reference"`
		} `json:"images"`
	}
	if err := json.Unmarshal(raw, &lock); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrImage, path, err)
	}
	refs := make(map[string]string, len(lock.Images))
	for kind, image := range lock.Images {
		if image.Reference == "" {
			return nil, fmt.Errorf("%w: %s: %s has no reference", ErrImage, path, kind)
		}
		refs[kind] = image.Reference
	}
	return refs, nil
}

// pinnedByDigest reports whether reference ends in @sha256:<hex>.
func pinnedByDigest(reference string) bool {
	_, digest, _ := strings.Cut(reference, "@")
	return digestPattern.MatchString(digest)
}

// WorkerArtifacts are what one release published of the worker artifacts,
// which DescribeWorker records. The paths are as the process reads them.
type WorkerArtifacts struct {
	Version, Revision string
	// Image is the worker image pinned by its index digest, and Platforms
	// its platforms' manifest digests by os/architecture.
	Image     string
	Platforms map[string]string
	// Binaries is the directory of the binaries the image holds.
	Binaries string
	// ChartSource is the chart's OCI repository, ChartDigest the digest
	// helm push printed, and ChartPackage the .tgz pushed.
	ChartSource, ChartDigest, ChartPackage string
	// Lock is the runner image lock whose pins the release's server runs.
	Lock string
	// SignerRef is the ref of the run that signed the artifacts; empty is
	// MainRef.
	SignerRef string
}

// DescribeWorker is worker-artifacts.json: the worker artifact contract of
// one release, the image and chart digests, the binaries' SHA-256, the
// runner images the release pins and the identity that signed them.
func DescribeWorker(w WorkerArtifacts) (map[string]any, error) {
	if !pinnedByDigest(w.Image) || !digestPattern.MatchString(w.ChartDigest) {
		return nil, fmt.Errorf("%w: artifacts must be pinned by digest", ErrImage)
	}
	sums, err := BinarySums(w.Binaries)
	if err != nil {
		return nil, err
	}
	chart, err := os.ReadFile(w.ChartPackage) //nolint:gosec // the chart package the caller names
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImage, err)
	}
	runners, err := RunnerReferences(w.Lock)
	if err != nil {
		return nil, err
	}
	signer, err := SignerAt("worker-artifacts.yml", signerRef(w.SignerRef))
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(chart)
	return map[string]any{
		"schema": ManifestSchema, "kind": "worker-artifacts", "version": w.Version, "revision": w.Revision,
		"controller_image": w.Image, "bootstrap_image": w.Image, "platforms": orEmpty(w.Platforms), "binaries": sums,
		"fips": fips(),
		"chart": map[string]any{
			"source": w.ChartSource, "version": w.Version, "digest": w.ChartDigest,
			"sha256": "sha256:" + hex.EncodeToString(sum[:]),
		},
		"runner_images": runners,
		"signature":     map[string]any{"identity": signer, "issuer": Issuer},
	}, nil
}

// ServerImage is what one release published of the server image, which
// DescribeServer records.
type ServerImage struct {
	Version, Revision string
	// Image is the server image pinned by its index digest, and Platforms
	// its platforms' manifest digests by os/architecture.
	Image     string
	Platforms map[string]string
	// Binaries is the directory of the binaries the image holds.
	Binaries string
	// SignerRef is the ref of the run that signed the image; empty is
	// MainRef.
	SignerRef string
}

// DescribeServer is server-image.json: the server image contract of one
// release, the digest a deployment pins and the user, entrypoint and ports
// it runs with.
func DescribeServer(s ServerImage) (map[string]any, error) {
	if !pinnedByDigest(s.Image) {
		return nil, fmt.Errorf("%w: the server image must be pinned by digest: %s", ErrImage, s.Image)
	}
	sums, err := BinarySums(s.Binaries)
	if err != nil {
		return nil, err
	}
	c, err := ContractOf(TargetServer)
	if err != nil {
		return nil, err
	}
	signer, err := SignerAt("server-image.yml", signerRef(s.SignerRef))
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"schema": ManifestSchema, "kind": "server-image", "version": s.Version, "revision": s.Revision,
		"image": s.Image, "platforms": orEmpty(s.Platforms), "binaries": sums,
		"user": c.User, "entrypoint": c.Entrypoint, "ports": c.Ports,
		"fips":      fips(),
		"signature": map[string]any{"identity": signer, "issuer": Issuer},
	}, nil
}

// orEmpty is m, or an empty map for nil, which JSON writes as {} rather
// than null.
func orEmpty(m map[string]string) map[string]string {
	if m == nil {
		return map[string]string{}
	}
	return maps.Clone(m)
}

// WriteJSON writes value with every object's keys sorted, a two-space
// indent, ": " after each key and a final newline, the published
// documents' bytes, so one release's document diffs line by line with the
// last. It refuses a key or string holding a byte above 0x7E, which those
// documents spell as a \u escape and this encoder would write raw.
func WriteJSON(path string, value any) error {
	raw, err := encodeJSON(value)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, raw, 0o644); err != nil { //nolint:gosec // the published contracts are public
		return fmt.Errorf("%w: %w", ErrImage, err)
	}
	return nil
}

// encodeJSON is what WriteJSON writes. Marshalling value and decoding the
// bytes into maps sorts every object's keys when they are encoded again,
// and json.Number keeps each number's spelling.
func encodeJSON(value any) ([]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImage, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var generic any
	if err := dec.Decode(&generic); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImage, err)
	}
	if err := asciiOnly(generic); err != nil {
		return nil, err
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(generic); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImage, err)
	}
	return out.Bytes(), nil
}

// asciiOnly refuses a key or string of v holding a byte above 0x7E.
func asciiOnly(v any) error {
	check := func(s string) error {
		for i := range len(s) {
			if s[i] > 0x7e {
				return fmt.Errorf("%w: %q holds a byte above 0x7E, which this JSON does not write", ErrImage, s)
			}
		}
		return nil
	}
	switch v := v.(type) {
	case string:
		return check(v)
	case []any:
		for _, e := range v {
			if err := asciiOnly(e); err != nil {
				return err
			}
		}
	case map[string]any:
		for k, e := range v {
			if err := check(k); err != nil {
				return err
			}
			if err := asciiOnly(e); err != nil {
				return err
			}
		}
	}
	return nil
}

// ManifestSettings are what both manifest commands record. The keys are
// their flags.
type ManifestSettings struct {
	// Version is the release's version.
	Version string `mapstructure:"version"`
	// Image is the pushed image, pinned by its index digest; the registry
	// supplies its platforms.
	Image string `mapstructure:"image"`
	// Binaries is the directory of the binaries the image holds.
	Binaries string `mapstructure:"binaries"`
	// Out is the file to write.
	Out string `mapstructure:"out"`
	// Revision is the commit the release was built from; empty is the
	// repository's HEAD.
	Revision string `mapstructure:"revision"`
	// SignerRef is the ref of the run that signs the publication, which
	// the contract records in its signing identity.
	SignerRef string `mapstructure:"signer-ref"`
}

// WorkerManifestSettings are what manifest worker records: the image's
// and the worker chart's OCI repository, pushed digest and package.
type WorkerManifestSettings struct {
	ManifestSettings `mapstructure:",squash"`
	ChartSource      string `mapstructure:"chart-source"`
	ChartDigest      string `mapstructure:"chart-digest"`
	ChartPackage     string `mapstructure:"chart-package"`
}

// ManifestWorker writes worker-artifacts.json to s.Out. The paths are
// relative to the repository root or absolute.
func ManifestWorker(ctx context.Context, t Tools, s WorkerManifestSettings) error {
	if s.Version == "" || s.Image == "" || s.Binaries == "" || s.Out == "" ||
		s.ChartSource == "" || s.ChartDigest == "" || s.ChartPackage == "" {
		return fmt.Errorf("%w: --version, --image, --binaries, --chart-source, --chart-digest, --chart-package and --out need a value", ErrImage)
	}
	platforms, revision, err := published(ctx, t, s.ManifestSettings)
	if err != nil {
		return err
	}
	value, err := DescribeWorker(WorkerArtifacts{
		Version: s.Version, Revision: revision, Image: s.Image, Platforms: platforms,
		Binaries: within(t.Root, s.Binaries), ChartSource: s.ChartSource, ChartDigest: s.ChartDigest,
		ChartPackage: within(t.Root, s.ChartPackage), Lock: filepath.Join(t.Root, filepath.FromSlash(RunnerLock)),
		SignerRef: s.SignerRef,
	})
	if err != nil {
		return err
	}
	return WriteJSON(within(t.Root, s.Out), value)
}

// ManifestServer writes server-image.json to s.Out. The paths are
// relative to the repository root or absolute.
func ManifestServer(ctx context.Context, t Tools, s ManifestSettings) error {
	if s.Version == "" || s.Image == "" || s.Binaries == "" || s.Out == "" {
		return fmt.Errorf("%w: --version, --image, --binaries and --out need a value", ErrImage)
	}
	platforms, revision, err := published(ctx, t, s)
	if err != nil {
		return err
	}
	value, err := DescribeServer(ServerImage{
		Version: s.Version, Revision: revision, Image: s.Image, Platforms: platforms,
		Binaries: within(t.Root, s.Binaries), SignerRef: s.SignerRef,
	})
	if err != nil {
		return err
	}
	return WriteJSON(within(t.Root, s.Out), value)
}

// published are the pushed image's platform digests and the revision a
// manifest records.
func published(ctx context.Context, t Tools, s ManifestSettings) (map[string]string, string, error) {
	revision, err := revisionOr(ctx, t, s.Revision)
	if err != nil {
		return nil, "", err
	}
	platforms, err := PlatformDigests(ctx, t, s.Image)
	if err != nil {
		return nil, "", err
	}
	return platforms, revision, nil
}
