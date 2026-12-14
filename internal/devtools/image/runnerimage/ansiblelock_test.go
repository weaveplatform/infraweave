package runnerimage

import (
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

// base is the image the fake resolves ansible-core on.
const base = "alpine:3.25.0@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc"

// resolver is a docker fake whose docker run writes the wheels of
// ansible-core $VERSION and PyYAML 6.0.3, as the resolving container does.
func resolver(t *testing.T) *dockerFake {
	t.Helper()
	return &dockerFake{answer: func(args []string, stdout, _ io.Writer) error {
		if args[0] != "run" {
			return nil
		}
		i := slices.Index(args, "--env")
		version := strings.TrimPrefix(args[i+1], "VERSION=")
		_, err := stdout.Write(wheelTar(t, map[string]string{"ansible-core": version, "PyYAML": "6.0.3"}))
		return err
	}}
}

// serveWheels serves PyPI's files of ansible-core at each version and of
// PyYAML 6.0.3: a sum of the version's digit for ansible-core's wheel,
// and two wheels, one listed twice, beside a yanked wheel and a source
// archive for PyYAML.
func serveWheels(f *fakeUpstream, versions ...string) {
	for _, v := range versions {
		f.wheels["ansible-core/"+v] = []map[string]any{
			{"packagetype": "bdist_wheel", "digests": map[string]string{"sha256": strings.Repeat(v[len(v)-1:], 64)}},
		}
	}
	f.wheels["PyYAML/6.0.3"] = []map[string]any{
		{"packagetype": "bdist_wheel", "digests": map[string]string{"sha256": strings.Repeat("c", 64)}},
		{"packagetype": "bdist_wheel", "digests": map[string]string{"sha256": strings.Repeat("b", 64)}},
		{"packagetype": "bdist_wheel", "digests": map[string]string{"sha256": strings.Repeat("c", 64)}},
		{"packagetype": "bdist_wheel", "yanked": true, "digests": map[string]string{"sha256": strings.Repeat("d", 64)}},
		{"packagetype": "sdist", "digests": map[string]string{"sha256": strings.Repeat("e", 64)}},
	}
}

// lockOf is the lock serveWheels' files make of ansible-core version.
func lockOf(version string) string {
	return "# Alpine-resolved ansible-core and dependencies; official hashes for both architectures.\n" +
		"ansible-core==" + version + " \\\n" +
		"    --hash=sha256:" + strings.Repeat(version[len(version)-1:], 64) + "\n" +
		"PyYAML==6.0.3 \\\n" +
		"    --hash=sha256:" + strings.Repeat("b", 64) + " \\\n" +
		"    --hash=sha256:" + strings.Repeat("c", 64) + "\n"
}

func TestUnitAnsibleLockPinsEveryResolvedWheelWithItsHashes(t *testing.T) {
	f := newFakeUpstream(t)
	serveWheels(f, "2.22.2")
	d := resolver(t)
	got, err := AnsibleLock(t.Context(), d.tools(t.TempDir(), io.Discard), f.upstream(""), "2.22.2", base)
	if err != nil {
		t.Fatal(err)
	}
	if want := lockOf("2.22.2"); got != want {
		t.Errorf("lock\n%s\nwant\n%s", got, want)
	}
	if want := []string{"docker run --rm -i --env VERSION=2.22.2 " + base + " sh -e"}; !slices.Equal(d.lines(), want) {
		t.Errorf("ran %v; want %v", d.lines(), want)
	}
	if len(d.stdins) != 1 || d.stdins[0] != resolveScript || !strings.HasSuffix(resolveScript, "tar -C /tmp/wheels -cf - .\n") {
		t.Errorf("standard input %q", d.stdins)
	}
	if want := []string{"GET /pypi/ansible-core/2.22.2/json", "GET /pypi/PyYAML/6.0.3/json"}; !slices.Equal(f.requests(), want) {
		t.Errorf("requests %v; want %v, by lower-cased name", f.requests(), want)
	}
}

func TestUnitAnsibleLockRefusesAPackageWithoutWheelsOrMetadata(t *testing.T) {
	f := newFakeUpstream(t)
	serveWheels(f, "2.22.2")
	f.wheels["PyYAML/6.0.3"] = f.wheels["PyYAML/6.0.3"][3:]
	_, err := AnsibleLock(t.Context(), resolver(t).tools(t.TempDir(), io.Discard), f.upstream(""), "2.22.2", base)
	wantError(t, "only a yanked wheel and a source archive", err, "PyYAML 6.0.3: no non-yanked wheels")

	broken := &dockerFake{answer: func(_ []string, stdout, _ io.Writer) error {
		_, err := stdout.Write(wheelTar(t, map[string]string{"": "1.0.0"}))
		return err
	}}
	_, err = AnsibleLock(t.Context(), broken.tools(t.TempDir(), io.Discard), f.upstream(""), "2.22.2", base)
	if !errors.Is(err, errNoMetadata) {
		t.Errorf("a wheel without a name: %v", err)
	}
	failed := &dockerFake{answer: func([]string, io.Writer, io.Writer) error { return errors.New("pip failed") }}
	_, err = AnsibleLock(t.Context(), failed.tools(t.TempDir(), io.Discard), f.upstream(""), "2.22.2", base)
	wantError(t, "a failed container", err, "resolve ansible-core 2.22.2")
}
