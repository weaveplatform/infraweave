//go:build unix

package exec_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/agent/exec"
)

// TestUnitExecCustomInputs checks that planning uploads the custom plan policy
// inputs its hooks left in the project root: a link's file and a file with no
// key included; directories, other directories' files and other spellings of
// the suffix not.
func TestUnitExecCustomInputs(t *testing.T) {
	w := newWorld(t)
	outside := filepath.Join(t.TempDir(), "outside.json")
	if err := os.WriteFile(outside, []byte(`{"linked":true}`), 0o600); err != nil {
		t.Fatal(err)
	}
	w.h.Spec.Hooks = map[string][]string{
		"before_init": {`echo '{"n":12345678901234567890}' > scan.custom.spacelift.json`},
		"after_plan": {
			`echo '{}' > .custom.spacelift.json`,
			`echo null > nothing.custom.spacelift.json`,
			"ln -s " + outside + " link.custom.spacelift.json",
			"mkdir -p dir.custom.spacelift.json sub",
			`echo '{}' > sub/deep.custom.spacelift.json`,
			`echo '{}' > case.Custom.spacelift.json`,
		},
	}
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(w.opened(5, exec.CustomInputsArtifact), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]json.RawMessage{
		"": json.RawMessage(`{}`), "link": json.RawMessage(`{"linked":true}`),
		"nothing": json.RawMessage(`null`), "scan": json.RawMessage(`{"n":12345678901234567890}`),
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("custom inputs = %s, want %s", got, want)
	}
	if line := "Loading custom plan policy inputs...\n4 custom plan policy inputs found: , link, nothing, scan\n"; !strings.Contains(w.out.String(), line) {
		t.Errorf("output lacks %q: %s", line, w.out.String())
	}
}

// TestUnitExecCustomInputsNone checks that a run without the files says so and
// uploads no artifact for them.
func TestUnitExecCustomInputsNone(t *testing.T) {
	w := newWorld(t)
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.out.String(), "Loading custom plan policy inputs...\n0 custom plan policy inputs found\n") {
		t.Errorf("output: %s", w.out.String())
	}
	if strings.Contains(strings.Join(w.w.taken, "\n"), exec.CustomInputsArtifact) {
		t.Errorf("taken: %q", w.w.taken)
	}
}

// TestUnitExecCustomInputsFail checks that planning fails, naming the file,
// on one that is no single JSON object, that cannot be read, and on files
// larger in total than their limit.
func TestUnitExecCustomInputsFail(t *testing.T) {
	const unmarshal = "failed to unmarshal as a JSON object custom policy input file bad.custom.spacelift.json: "
	for name, c := range map[string]struct{ hook, want string }{
		"an array": {
			hook: `echo '[1]' > bad.custom.spacelift.json`,
			want: unmarshal + "json: cannot unmarshal array into Go value of type map[string]interface {}",
		},
		"two values": {
			hook: `echo '{}{}' > bad.custom.spacelift.json`,
			want: unmarshal + "invalid character '{' after top-level value",
		},
		"an empty file": {
			hook: `: > bad.custom.spacelift.json`,
			want: unmarshal + "unexpected end of JSON input",
		},
		"a dangling link": {
			hook: `ln -s missing bad.custom.spacelift.json`,
			want: "read custom policy input file bad.custom.spacelift.json: ",
		},
		"too large in total": {
			hook: `dd if=/dev/zero of=a.custom.spacelift.json bs=1048576 count=25 2>/dev/null; echo '{}' > b.custom.spacelift.json`,
			want: "total size of custom policy inputs is 26214403 bytes, which is more than the limit of 26214400 bytes",
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.h.Spec.Hooks = map[string][]string{"after_plan": {c.hook}}
			_ = w.run()
			if line := "Failed to load custom plan policy inputs: "; !strings.Contains(w.out.String(), line) || !strings.Contains(w.out.String(), c.want) {
				t.Errorf("output lacks %q: %s", c.want, w.out.String())
			}
			events := w.events()
			if last := events[len(events)-1]; !strings.HasPrefix(last, "PLANNING failed 5: The custom plan policy inputs could not be loaded: "+c.want) {
				t.Errorf("reports %q", events)
			}
		})
	}
}
