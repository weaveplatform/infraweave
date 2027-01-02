package runnerimage

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// snapshot is every file below root, by slash-separated path.
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	files := map[string]string{}
	err := repofiles.Walk(t, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = readFile(t, root, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestUnitGenerateLeavesTheCommittedFilesUnchanged(t *testing.T) {
	root := copyRepository(t, t.TempDir())
	before := snapshot(t, root)
	if err := Generate(root, true); err != nil {
		t.Fatalf("the committed files are not what generate writes: %v", err)
	}
	if err := Generate(root, false); err != nil {
		t.Fatal(err)
	}
	after := snapshot(t, root)
	for name, content := range before {
		if after[name] != content {
			t.Errorf("generate changed %s", name)
		}
	}
	if len(after) != len(before) {
		t.Errorf("generate wrote %d files; there were %d", len(after), len(before))
	}
}

func TestUnitGenerateCheckNamesWhatDiffers(t *testing.T) {
	root := copyRepository(t, t.TempDir())
	terraform := Directory + "/runner-terraform/Dockerfile"
	editJSON(t, root, Directory+"/versions.json", func(m map[string]any) {
		tf := object(m, "tools", "terraform")
		previous := object(tf, "previous")
		tf["version"], tf["sha256"] = previous["version"], previous["sha256"]
	})
	editJSON(t, root, Directory+"/images.lock.json", func(m map[string]any) {
		object(m, "images", "terraform")["tag"] = "tested-1.6.6-r9"
	})
	before := snapshot(t, root)
	err := Generate(root, true)
	wantError(t, "check", err, "generated files differ: "+terraform+", "+Generated)
	if !maps.Equal(snapshot(t, root), before) {
		t.Error("check wrote files")
	}
	if err := Generate(root, false); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, root, terraform); !strings.Contains(got, `image.version="1.6.6"`) {
		t.Errorf("generate did not render terraform 1.6.6:\n%s", got)
	}
	if got := readFile(t, root, Generated); !strings.Contains(got, "// Terraform is the terraform environment, tested-1.6.6-r9.") {
		t.Errorf("generate did not write the lock's tag:\n%s", got)
	}
	if err := Generate(root, true); err != nil {
		t.Errorf("check after generate: %v", err)
	}
}

func TestUnitGenerateWritesMissingPinsAndNoneWithoutALock(t *testing.T) {
	root := copyRepository(t, t.TempDir())
	want := readFile(t, root, Generated)
	writeFile(t, root, Generated, "")
	err := Generate(root, true)
	wantError(t, "stale pins", err, "generated files differ: "+Generated)
	pins := filepath.Join(root, filepath.FromSlash(Generated))
	if err := os.RemoveAll(filepath.Dir(pins)); err != nil {
		t.Fatal(err)
	}
	if err := Generate(root, false); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, root, Generated); got != want {
		t.Errorf("generate wrote\n%s\nwant\n%s", got, want)
	}

	root = copyRepository(t, t.TempDir())
	if err := os.RemoveAll(filepath.Join(root, filepath.FromSlash(Directory), "images.lock.json")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, root, Generated, "stale\n")
	if err := Generate(root, true); err != nil {
		t.Errorf("without a lock nothing is pinned: %v", err)
	}
}

func TestUnitGenerateRefusesAnAnsibleLockOfAnotherVersion(t *testing.T) {
	root := copyRepository(t, t.TempDir())
	editJSON(t, root, Directory+"/versions.json", func(m map[string]any) {
		object(m, "tools", "ansible")["version"] = "2.21.7"
	})
	err := Generate(root, true)
	wantError(t, "another ansible-core", err, "refresh Ansible's dependency lock for the selected ansible-core")
}

func TestUnitGenerateRefusesAnIncompleteLockAnInvalidReferenceOrTag(t *testing.T) {
	for _, c := range []struct {
		name string
		edit func(map[string]any)
		want string
	}{
		{"schema", func(m map[string]any) { m["schema"] = 2 }, "incomplete image lock"},
		{"missing kind", func(m map[string]any) { delete(object(m, "images"), "pulumi") }, "incomplete image lock"},
		{"extra kind", func(m map[string]any) { object(m, "images")["terragrunt"] = object(m, "images", "pulumi") }, "incomplete image lock"},
		{"reference by tag", func(m map[string]any) {
			object(m, "images", "pulumi")["reference"] = Registry + "pulumi:3.279.0-r9"
		}, "invalid locked reference: " + Registry + "pulumi:3.279.0-r9"},
		{"another kind's reference", func(m map[string]any) {
			object(m, "images", "pulumi")["reference"] = object(m, "images", "ansible")["reference"]
		}, "invalid locked reference: " + Registry + "ansible@sha256:"},
		{"tested pulumi tag", func(m map[string]any) {
			object(m, "images", "pulumi")["tag"] = "tested-3.279.0-r9"
		}, "invalid release tag/platforms for pulumi"},
		{"test-support tag with a version", func(m map[string]any) {
			object(m, "images", "test-support")["tag"] = "1.0.0-r9"
		}, "invalid release tag/platforms for test-support"},
		{"revision zero", func(m map[string]any) {
			object(m, "images", "opentofu")["tag"] = "1.13.11-r0"
		}, "invalid release tag/platforms for opentofu"},
		{"one platform", func(m map[string]any) {
			delete(object(m, "images", "ansible", "platforms"), "linux/arm64")
		}, "invalid release tag/platforms for ansible"},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := copyRepository(t, t.TempDir())
			editJSON(t, root, Directory+"/images.lock.json", c.edit)
			wantError(t, c.name, Generate(root, true), c.want)
		})
	}
	root := copyRepository(t, t.TempDir())
	writeFile(t, root, Directory+"/images.lock.json", "{")
	wantError(t, "malformed lock", Generate(root, true), "images.lock.json")
}

func TestUnitGenerateRefusesInputsItCannotRender(t *testing.T) {
	root := copyRepository(t, t.TempDir())
	editJSON(t, root, Directory+"/versions.json", func(m map[string]any) { delete(object(m, "tools"), "pulumi") })
	wantError(t, "no pulumi", Generate(root, true), "versions.json has no pulumi")
	wantError(t, "no versions.json", Generate(t.TempDir(), true), "versions.json")
	root = copyRepository(t, t.TempDir())
	if err := os.RemoveAll(filepath.Join(root, filepath.FromSlash(Directory), "runner-pulumi")); err != nil {
		t.Fatal(err)
	}
	wantError(t, "no pulumi Dockerfile", Generate(root, true), "Dockerfile")
	root = copyRepository(t, t.TempDir())
	if err := os.RemoveAll(filepath.Join(root, filepath.FromSlash(Directory), "runner-ansible", "requirements.lock")); err != nil {
		t.Fatal(err)
	}
	wantError(t, "no Ansible lock", Generate(root, true), "requirements.lock")
}
