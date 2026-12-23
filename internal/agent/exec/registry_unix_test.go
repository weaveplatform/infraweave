//go:build unix

package exec_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
)

// homeOf gives w's commands a home directory of their own and answers it.
func homeOf(t *testing.T, w *world) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	w.environ = append(w.environ, "HOME="+home)
	return home
}

// TestUnitExecWritesTheRegistryCredential checks that a run's commands
// read ~/.terraformrc holding the run's in-run token for the registry
// host, readable by its owner alone, followed by each mounted file whose
// name ends .terraformrc in name order; and that a run with no in-run
// token writes none.
//
// ref: decision 0014 § "Authentication and authorization"; report 15 § 9.5
// ref: capture C356
func TestUnitExecWritesTheRegistryCredential(t *testing.T) {
	w := newWorld(t)
	home := homeOf(t, w)
	w.h.Spec.RegistryHost = "infraweave.example.test:8443"
	mirror := []byte(`credentials "mirror.example.test" { token = "placeholder" }`)
	extra := []byte(`credentials "extra.example.test" { token = "other" }`)
	plain := []byte("not a CLI configuration")
	w.h.Spec.Files = []wire.RunSpecFile{
		{Path: "z/mirror.terraformrc", Content: &mirror},
		{Path: "extra.terraformrc", Content: &extra},
		{Path: "notes.txt", Content: &plain},
	}
	w.h.Spec.Hooks["before_init"] = []string{`cat "$HOME/.terraformrc" >> "$TRACE"`}
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	want := []string{
		`credentials "infraweave.example.test:8443" {`,
		`  token = "api-token"`,
		`}`,
		string(extra),
		string(mirror),
	}
	if got := w.traced(); len(got) < len(want) || !slices.Equal(got[:len(want)], want) {
		t.Errorf("~/.terraformrc holds %q, want %q", got, want)
	}
	info, err := os.Stat(filepath.Join(home, ".terraformrc"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("~/.terraformrc is %v, %v, want mode 0600", info, err)
	}

	none := newWorld(t)
	home = homeOf(t, none)
	none.h.Spec.RegistryHost = "infraweave.example.test"
	none.h.Secrets.ApiToken = ""
	if err := none.run(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".terraformrc")); !os.IsNotExist(err) {
		t.Errorf("a run with no in-run token wrote ~/.terraformrc: %v", err)
	}
}

// TestUnitExecFailsWithNoHome checks that a run whose commands have no
// home directory to hold the registry credential fails, naming the path.
func TestUnitExecFailsWithNoHome(t *testing.T) {
	w := newWorld(t)
	missing := filepath.Join(t.TempDir(), "gone")
	w.environ = append(w.environ, "HOME="+missing)
	w.h.Spec.RegistryHost = "infraweave.example.test"
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	if got := w.events(); len(got) < 2 || !strings.HasPrefix(got[1], "INITIALIZING failed 4: ") || !strings.Contains(got[1], missing) {
		t.Errorf("the run reported %q, want INITIALIZING failed naming %s", got, missing)
	}
}

// TestUnitExecSetsTheRegistryToken checks that every run's commands read
// TG_TF_REGISTRY_TOKEN as the in-run token, Terragrunt or not, and that a
// stack's own value of it wins.
//
// ref: report 20 § 6.4
// ref: capture C356
func TestUnitExecSetsTheRegistryToken(t *testing.T) {
	for name, own := range map[string]string{"the runner's": "", "the stack's": "mine"} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			homeOf(t, w)
			w.h.Spec.RegistryHost = "infraweave.example.test"
			want := "registry api-token api-token"
			if own != "" {
				w.h.Spec.Environment = append(w.h.Spec.Environment, wire.RunSpecVariable{Name: "TG_TF_REGISTRY_TOKEN", Value: &own})
				want = "registry " + own + " api-token"
			}
			w.h.Spec.Hooks["before_init"] = []string{hook("registry", "TG_TF_REGISTRY_TOKEN", "INFRAWEAVE_API_TOKEN")}
			if err := w.run(); err != nil {
				t.Fatal(err)
			}
			if got := w.traced(); !slices.Contains(got, want) {
				t.Errorf("the hook read %q, want %q", got, want)
			}
		})
	}
}
