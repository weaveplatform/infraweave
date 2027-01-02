//go:build unix

package exec_test

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/agent/client"
	"github.com/weaveplatform/infraweave/internal/agent/exec"
	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/internal/agent/workspace"
	"github.com/weaveplatform/infraweave/internal/iac/plan"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/seal"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// opened is the artifact name a run recorded while planning at version,
// opened with the content key the server derives for it.
func (w *world) opened(version int64, name string) []byte {
	w.t.Helper()
	return w.openedIn(kernel.RunStatePlanning, version, name)
}

// openedIn is the artifact name a run recorded in state at version,
// opened with the content key the server derives for it.
func (w *world) openedIn(state kernel.RunState, version int64, name string) []byte {
	w.t.Helper()
	acct, err := kernel.ParseAccountID(acctID)
	if err != nil {
		w.t.Fatal(err)
	}
	run, err := kernel.ParseULID(runID)
	if err != nil {
		w.t.Fatal(err)
	}
	key, err := seal.ArtifactKey(w.h.Secrets.ArtifactKey,
		kernel.RunObjectKey(acct, run, state, version, name))
	if err != nil {
		w.t.Fatal(err)
	}
	r, err := seal.NewReader(bytes.NewReader(w.w.recorded[name]), key)
	if err != nil {
		w.t.Fatal(err)
	}
	b, err := io.ReadAll(r)
	if err != nil {
		w.t.Fatalf("open %s: %v", name, err)
	}
	return b
}

// TestUnitExecSave checks that planning saves the plan's JSON and its
// changes, which the server opens with the run's artifact key, and the
// workspace, which only the pool's key opens and which holds the plan
// file but not a link out of it, which the log names, before its
// succeeded report.
func TestUnitExecSave(t *testing.T) {
	w := newWorld(t)
	content := []byte("mounted\n")
	w.h.Spec.Files = []wire.RunSpecFile{{Path: "a.txt", Content: &content}}
	w.h.Spec.Hooks = map[string][]string{
		"after_plan": {"echo kept > note.txt", "ln -s /etc/hosts hosts"},
	}
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.out.String(), "infraweave: the workspace's source/hosts is not saved: it is "+
		"a link that leaves the workspace, a device, a pipe or a socket\n") {
		t.Errorf("output: %s", w.out.String())
	}
	equal(t, "reports", w.events(), []string{
		"INITIALIZING started 3", "INITIALIZING succeeded 4", "PLANNING succeeded 5",
	})
	var got, want any
	if json.Unmarshal(w.opened(5, exec.PlanArtifact), &got) != nil || json.Unmarshal([]byte(planJSON), &want) != nil || !reflect.DeepEqual(got, want) {
		t.Error("saved plan changed the structural document")
	}
	changes, err := plan.Read(bytes.NewReader(w.opened(5, exec.ChangesArtifact)))
	if err != nil || len(changes) != 1 || changes[0].Address != "terraform_data.x" {
		t.Errorf("changes.json = %+v, %v", changes, err)
	}
	saved := w.w.recorded[exec.WorkspaceName]
	if bytes.Contains(saved, []byte("binary-plan")) {
		t.Error("the saved workspace holds the plan in plaintext")
	}
	dir := filepath.Join(t.TempDir(), "restored")
	if err := workspace.Read(bytes.NewReader(saved), dir, w.pool, runID, 1<<20); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"source/infraweave.plan": "binary-plan\n", "source/note.txt": "kept\n",
		"a.txt": "mounted\n",
	} {
		if b, err := repofiles.Read(t, filepath.Join(dir, name)); err != nil || string(b) != want {
			t.Errorf("%s = %q, %v", name, b, err)
		}
	}
}

// TestUnitExecSaveNoWorkspace checks that a proposed run and a plan that
// changes nothing save the plan's results and no workspace, since neither
// waits for confirmation.
func TestUnitExecSaveNoWorkspace(t *testing.T) {
	for name, edit := range map[string]func(w *world){
		"a proposed run": func(w *world) { w.h.Spec.Run.Type = wire.PROPOSED },
		"no changes": func(w *world) {
			if err := os.WriteFile(w.plan, []byte(`{"format_version":"1.2"}`), 0o600); err != nil {
				w.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			edit(w)
			if err := w.run(); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(strings.Join(w.w.taken, "\n"),
				"artifacts 5: artifact plan.json, artifact changes.json\n") {
				t.Errorf("taken: %q", w.w.taken)
			}
			if strings.Contains(w.out.String(), "saved the workspace") {
				t.Errorf("output: %s", w.out.String())
			}
		})
	}
}

// TestUnitExecSaveDestroy checks that a destroy run's planning saves the
// workspace even when its plan changes nothing, since a plan policy's
// warning holds it for confirmation whatever it changes.
func TestUnitExecSaveDestroy(t *testing.T) {
	w := newWorld(t)
	w.h.Spec.Run.Type = wire.DESTROY
	if err := os.WriteFile(w.plan, []byte(`{"format_version":"1.2"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	if _, ok := w.w.recorded[exec.WorkspaceName]; !ok {
		t.Errorf("a destroy run saved no workspace: %q", w.w.taken)
	}
}

// TestUnitExecSaveFails checks that planning fails, with a note that says
// why, when its results cannot be saved: a workspace file that holds the
// run token, a pool key that is no P-256 point, a specification with no
// account, and uploads the worker API refuses.
func TestUnitExecSaveFails(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(w *world)
		want string
	}{
		"the run token in a file": {
			edit: func(w *world) {
				w.h.Spec.StateBackend = &wire.RunSpecStateBackend{Path: "/state/v1/stacks/infra"}
				w.h.Spec.Hooks = map[string][]string{
					"after_plan": {`mkdir -p out && echo "$TF_HTTP_PASSWORD" > out/leak.txt`},
				}
			},
			want: "The workspace could not be saved for the plan's confirmation: archive the " +
				"workspace: a file of the workspace holds one of the run's credentials: the file " +
				"source/out/leak.txt.",
		},
		"the run token in a link": {
			edit: func(w *world) {
				w.h.Spec.StateBackend = &wire.RunSpecStateBackend{Path: "/state/v1/stacks/infra"}
				w.h.Spec.Hooks = map[string][]string{
					"after_plan": {`ln -s "$TF_HTTP_PASSWORD" l`},
				}
			},
			want: "the link source/l.",
		},
		"a pool key that is no point": {
			edit: func(w *world) { w.h.PoolKey = []byte{4, 1, 2} },
			want: "The workspace could not be saved for the plan's confirmation: the pool's key: ",
		},
		"no account": {
			edit: func(w *world) { w.h.Spec.Run.Account = "" },
			want: "The run's specification names no account: ",
		},
		"a refused upload": {
			edit: func(w *world) { w.w.uploads = &client.Error{Op: "upload-urls", Status: 403} },
			want: "The plan's results could not be uploaded: ",
		},
		"other uploads": {
			edit: func(w *world) { w.w.rename = true },
			want: "The plan's results could not be uploaded: the worker API answered other " +
				"uploads than declared.",
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			c.edit(w)
			if err := w.run(); err != nil {
				t.Fatal(err)
			}
			events := w.events()
			if last := events[len(events)-1]; !strings.HasPrefix(last, "PLANNING failed 5: ") ||
				!strings.Contains(last, c.want) {
				t.Errorf("the last report: %s, want %s", last, c.want)
			}
			if strings.Contains(strings.Join(events, "\n"), "ghs_ssss") {
				t.Errorf("a report names the token: %q", events)
			}
		})
	}
}

// applying is a world whose run resumes in a new container after its
// plan's confirmation, at state version 8.
func applying(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.h.Assigned, w.h.StateVersion, w.w.version = wire.AssignmentStatePREPARINGAPPLY, 8, 8
	return w
}

// TestUnitExecSaveOutputs checks that applying saves the outputs' JSON,
// which the server opens with the run's artifact key, before its
// succeeded report; that the sensitive output keeps its value only when
// both the launcher and the stack allow it, and otherwise has none while
// the other output keeps its own; and that the sensitive value reaches
// no log and no object in plaintext.
func TestUnitExecSaveOutputs(t *testing.T) {
	dropped := `{"name":{"sensitive":false,"type":"string","value":"web"},` +
		`"password":{"sensitive":true,"type":"string"}}` + "\n"
	for name, c := range map[string]struct {
		launcher, stack bool
		want            string
	}{
		"neither allows it":  {want: dropped},
		"the launcher alone": {launcher: true, want: dropped},
		"the stack alone":    {stack: true, want: dropped},
		"both allow it":      {launcher: true, stack: true, want: outputsJSON},
	} {
		t.Run(name, func(t *testing.T) {
			w := applying(t)
			w.h.SensitiveOutputUpload = c.launcher
			w.h.Spec.Stack.EnableSensitiveOutputUpload = c.stack
			if err := w.run(); err != nil {
				t.Fatal(err)
			}
			equal(t, "reports", w.events(), []string{"APPLYING started 8", "APPLYING succeeded 9"})
			equal(t, "taken", w.w.taken[len(w.w.taken)-3:], []string{
				"artifacts 9: artifact outputs.json", "artifacts 9: observability trace-APPLYING.otlp", "report APPLYING succeeded",
			})
			if got := string(w.openedIn(kernel.RunStateApplying, 9, exec.OutputsArtifact)); got !=
				c.want {
				t.Errorf("outputs.json = %q, want %q", got, c.want)
			}
			if bytes.Contains(w.w.recorded[exec.OutputsArtifact], []byte("hunter2")) ||
				strings.Contains(w.out.String(), "hunter2") {
				t.Error("the sensitive output is in plaintext")
			}
		})
	}
}

// TestUnitExecSaveOutputsFails checks that applying fails, with a note
// that says why, when its outputs cannot be had or saved: a getOutputs
// command that fails, outputs that are not the tool's JSON, a
// specification with no account, and uploads the worker API refuses.
func TestUnitExecSaveOutputsFails(t *testing.T) {
	for name, c := range map[string]struct {
		edit func(w *world)
		want string
	}{
		"a failed command": {
			edit: func(w *world) { w.environ = append(w.environ, "EXIT_output=4") },
			want: "The getOutputs command failed with exit status 4.",
		},
		"not the tool's JSON": {
			edit: func(w *world) {
				w.environ = append(w.environ, "OUTPUTS=/dev/null")
			},
			want: "The outputs' JSON could not be read: plan: the document is malformed: ",
		},
		"no account": {
			edit: func(w *world) { w.h.Spec.Run.Account = "" },
			want: "The run's specification names no account: ",
		},
		"a refused upload": {
			edit: func(w *world) { w.w.uploads = &client.Error{Op: "upload-urls", Status: 403} },
			want: "The outputs could not be uploaded: ",
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := applying(t)
			c.edit(w)
			if err := w.run(); err != nil {
				t.Fatal(err)
			}
			events := w.events()
			if last := events[len(events)-1]; !strings.HasPrefix(last, "APPLYING failed 9: ") ||
				!strings.Contains(last, c.want) {
				t.Errorf("the last report: %s, want %s", last, c.want)
			}
		})
	}
}
