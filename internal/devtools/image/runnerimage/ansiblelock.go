package runnerimage

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// resolveBound bounds the container that resolves ansible-core's wheels:
// an apk install and a pip download.
const resolveBound = 15 * time.Minute

// resolveScript downloads ansible-core $VERSION and its dependencies as
// wheels with the image's own Alpine Python, which is what the runner
// image installs them with, and writes them as a tar to standard output.
// The wheels' names and versions are read from their metadata in Go.
const resolveScript = `apk add --no-cache python3 py3-pip >&2
python3 -m venv /tmp/lock
/tmp/lock/bin/pip download --only-binary=:all: "ansible-core==$VERSION" -d /tmp/wheels >&2
tar -C /tmp/wheels -cf - .
`

// lockHeader is the first line of every Ansible dependency lock.
const lockHeader = "# Alpine-resolved ansible-core and dependencies; official hashes for both architectures."

// AnsibleLock is the pip requirements lock of ansible-core version and the
// wheels it depends on as base resolves them: each package pinned to its
// version with the SHA-256 of every wheel PyPI publishes for it that is
// not yanked, so pip installs on either architecture and refuses any
// other file.
func AnsibleLock(ctx context.Context, t image.Tools, u Upstream, version, base string) (string, error) {
	var wheels bytes.Buffer
	err := command.Run(ctx, t.Runner, command.Spec{
		Path: t.Docker, Args: []string{"run", "--rm", "-i", "--env", "VERSION=" + version, base, "sh", "-e"},
		Dir: t.Root, Stdin: strings.NewReader(resolveScript), Stdout: &wheels, Stderr: t.Stderr,
		Bound: resolveBound, Label: "docker run " + base, Progress: t.Progress, Where: t.Where,
	})
	if err != nil {
		return "", fmt.Errorf("%w: resolve ansible-core %s: %w", ErrRunnerImage, version, err)
	}
	packages, err := wheelPackages(&wheels)
	if err != nil {
		return "", fmt.Errorf("%w: resolve ansible-core %s: %w", ErrRunnerImage, version, err)
	}
	names := make([]string, 0, len(packages))
	for name := range packages {
		names = append(names, name)
	}
	slices.SortFunc(names, func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	lines := []string{lockHeader}
	for _, name := range names {
		pin := packages[name]
		sums, err := u.wheelSums(ctx, name, pin)
		if err != nil {
			return "", err
		}
		hashes := make([]string, len(sums))
		for i, sum := range sums {
			hashes[i] = "    --hash=sha256:" + sum
		}
		lines = append(lines, name+"=="+pin+" \\\n"+strings.Join(hashes, " \\\n"))
	}
	return strings.Join(lines, "\n") + "\n", nil
}

// wheelSums are the sorted SHA-256 sums of the wheels PyPI publishes for
// name at version that are not yanked.
func (u Upstream) wheelSums(ctx context.Context, name, version string) ([]string, error) {
	var doc struct {
		URLs []struct {
			PackageType string `json:"packagetype"`
			Yanked      bool   `json:"yanked"`
			Digests     struct {
				SHA256 string `json:"sha256"`
			} `json:"digests"`
		} `json:"urls"`
	}
	u = u.resolved()
	if err := u.fetchJSON(ctx, u.PyPI+"/pypi/"+name+"/"+version+"/json", nil, &doc); err != nil {
		return nil, err
	}
	sums := make([]string, 0, len(doc.URLs))
	for _, f := range doc.URLs {
		if f.PackageType == "bdist_wheel" && !f.Yanked && !slices.Contains(sums, f.Digests.SHA256) {
			sums = append(sums, f.Digests.SHA256)
		}
	}
	if len(sums) == 0 {
		return nil, fmt.Errorf("%w: %s %s: no non-yanked wheels", ErrRunnerImage, name, version)
	}
	slices.Sort(sums)
	return sums, nil
}

// errNoMetadata is a wheel without the METADATA of a .dist-info
// directory, or whose METADATA names no package or version.
var errNoMetadata = errors.New("no package name and version in METADATA")

// wheelPackages reads the tar of wheels r holds and returns each wheel's
// package name and version, as its METADATA spells them: the project's
// own spelling, such as PyYAML, which a wheel's file name normalises.
func wheelPackages(r io.Reader) (map[string]string, error) {
	packages := map[string]string{}
	archive := tar.NewReader(r)
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return packages, nil
		}
		if err != nil {
			return nil, fmt.Errorf("wheel archive: %w", err)
		}
		if header.Typeflag != tar.TypeReg || !strings.HasSuffix(path.Base(header.Name), ".whl") {
			continue
		}
		raw, err := io.ReadAll(archive)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", header.Name, err)
		}
		name, version, err := wheelMetadata(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", header.Name, err)
		}
		packages[name] = version
	}
}

// wheelMetadata is the Name and Version of the first .dist-info/METADATA
// in the wheel raw holds.
func wheelMetadata(raw []byte) (name, version string, err error) {
	wheel, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return "", "", fmt.Errorf("wheel: %w", err)
	}
	i := slices.IndexFunc(wheel.File, func(f *zip.File) bool { return strings.HasSuffix(f.Name, ".dist-info/METADATA") })
	if i < 0 {
		return "", "", errNoMetadata
	}
	f, err := wheel.File[i].Open()
	if err != nil {
		return "", "", fmt.Errorf("METADATA: %w", err)
	}
	defer func() { _ = f.Close() }()
	// The headers end at the first blank line; a METADATA without a
	// description ends at the end of the file instead.
	header, err := textproto.NewReader(bufio.NewReader(f)).ReadMIMEHeader()
	if err != nil && !errors.Is(err, io.EOF) {
		return "", "", fmt.Errorf("METADATA: %w", err)
	}
	name, version = header.Get("Name"), header.Get("Version")
	if name == "" || version == "" {
		return "", "", errNoMetadata
	}
	return name, version, nil
}
