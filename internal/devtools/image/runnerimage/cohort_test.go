package runnerimage

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestUnitCohortContextRendersACopyAndTakesTheCohortsAnsibleLock(t *testing.T) {
	root := copyRepository(t, t.TempDir())
	writeFile(t, root, Directory+"/runner-ansible/__pycache__/infraweave.cpython-315.pyc", "compiled")
	writeFile(t, root, Directory+"/runner-ansible/callback_plugins/stale.pyc", "compiled")
	in, err := ReadInputs(root)
	if err != nil {
		t.Fatal(err)
	}
	in.Cohorts = map[string][]Tool{"ansible": {{Version: "2.21.7"}}}
	dir, cleanup, err := CohortContext(root, "ansible", "2.21.7", in)
	if err != nil {
		t.Fatal(err)
	}
	if dir == "" || filepath.Base(dir) != "context" {
		t.Fatalf("context %q", dir)
	}
	source := filepath.Join(root, filepath.FromSlash(Directory), "runner-ansible")
	got, want := snapshot(t, dir), snapshot(t, source)
	for name := range want {
		if strings.HasSuffix(name, ".pyc") {
			delete(want, name)
		}
	}
	want["requirements.lock"] = want["cohorts/2.21.7.lock"]
	if !slices.Equal(slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want))) {
		t.Errorf("the context holds %v; want %v", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(want)))
	}
	for name, content := range want {
		if got[name] != content {
			t.Errorf("%s differs from the cohort's", name)
		}
	}

	tf := in.Tools["terraform"]
	in.Cohorts = map[string][]Tool{"terraform": {*tf.Previous}}
	tfDir, tfCleanup, err := CohortContext(root, "terraform", tf.Previous.Version, in)
	if err != nil {
		t.Fatal(err)
	}
	defer tfCleanup()
	wantDockerfile, err := Render("terraform", readFile(t, root, Directory+"/runner-terraform/Dockerfile"), in, tf.Previous)
	if err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, tfDir, "Dockerfile"); got != wantDockerfile || !strings.Contains(got, tf.Previous.Version) {
		t.Errorf("the context's Dockerfile is not rendered for %s:\n%s", tf.Previous.Version, got)
	}

	cleanup()
	if _, err := os.Stat(filepath.Dir(dir)); !os.IsNotExist(err) {
		t.Errorf("cleanup left %s: %v", dir, err)
	}
}

func TestUnitCohortContextRefusesAnUnapprovedVersion(t *testing.T) {
	root := copyRepository(t, t.TempDir())
	in, err := ReadInputs(root)
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"", in.Tools["terraform"].Version} {
		dir, cleanup, err := CohortContext(root, "terraform", version, in)
		cleanup()
		if dir != "" || err != nil {
			t.Errorf("version %q builds the kind's own directory; got %q, %v", version, dir, err)
		}
	}
	_, cleanup, err := CohortContext(root, "terraform", "1.0.0", in)
	cleanup()
	wantError(t, "an unapproved version", err, "terraform 1.0.0: version is not an approved build input")

	in.Cohorts = map[string][]Tool{"terraform": {{Version: "1.0.0"}}, "ansible": {{Version: "2.0.0"}}}
	_, cleanup, err = CohortContext(root, "terraform", "1.0.0", in)
	cleanup()
	wantError(t, "a version without checksums", err, "lists no SHA-256")
	_, cleanup, err = CohortContext(root, "ansible", "2.0.0", in)
	cleanup()
	wantError(t, "an Ansible version without a lock", err, "2.0.0.lock")
	_, cleanup, err = CohortContext(t.TempDir(), "ansible", "2.0.0", in)
	cleanup()
	wantError(t, "no kind directory", err, "runner-ansible")
}
