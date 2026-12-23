//go:build unix

package exec_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/agent/exec"
	"github.com/weaveplatform/infraweave/internal/agent/wire"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// write writes each file of files, by its path under the checkout.
func (w *world) write(files map[string]string) {
	w.t.Helper()
	for name, body := range files {
		p := filepath.Join(w.checkout, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			w.t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			w.t.Fatal(err)
		}
	}
}

// TestUnitExecParsesAModule performs a PARSE run straight after its
// preparation: the runner describes the module at the project root,
// with no tool and no hook, and records the document as
// module-metadata.json before it reports. A project root that is not a
// directory of the checkout fails the phase as a stack's run does.
//
// ref: report 15 § 6.6
// ref: capture C360
func TestUnitExecParsesAModule(t *testing.T) {
	w := newWorld(t)
	root := "network"
	w.h.Spec.Run.Type = wire.PARSE
	w.h.Spec.Stack.Name, w.h.Spec.Stack.ProjectRoot = "vpc", &root
	w.h.Spec.Hooks = map[string][]string{
		"before_init":    {hook("before_init")},
		"before_perform": {hook("before_perform")},
		"after_perform":  {hook("after_perform")},
	}
	w.write(map[string]string{
		"network/main.tf":                "variable \"cidr\" {}\n\noutput \"id\" {\n  value = var.cidr\n}\n",
		"network/modules/subnet/main.tf": "variable \"name\" {}\n",
	})
	if err := w.run(); err != nil {
		t.Fatal(err)
	}
	equal(t, "reports", w.events(), []string{"PERFORMING started 3", "PERFORMING succeeded 4"})
	equal(t, "trace", w.traced(), nil)
	var md struct {
		Root struct {
			Name   string `json:"name"`
			Inputs []struct {
				Name     string `json:"name"`
				Required bool   `json:"required"`
			} `json:"inputs"`
			Outputs []struct {
				Name string `json:"name"`
			} `json:"outputs"`
		} `json:"root"`
		Submodules []struct {
			Path string `json:"path"`
		} `json:"submodules"`
	}
	doc := w.openedIn(kernel.RunStatePerforming, 4, exec.ModuleMetadataArtifact)
	if err := json.Unmarshal(doc, &md); err != nil {
		t.Fatalf("the metadata %s: %v", doc, err)
	}
	if md.Root.Name != "vpc" || len(md.Root.Inputs) != 1 || md.Root.Inputs[0].Name != "cidr" || !md.Root.Inputs[0].Required ||
		len(md.Root.Outputs) != 1 || md.Root.Outputs[0].Name != "id" ||
		len(md.Submodules) != 1 || md.Submodules[0].Path != "modules/subnet" {
		t.Errorf("the metadata is %s, want the root vpc with the required input cidr, the output id and the submodule modules/subnet", doc)
	}

	t.Run("a project root that is not a directory of the checkout", func(t *testing.T) {
		w := newWorld(t)
		missing := "missing"
		w.h.Spec.Run.Type = wire.PARSE
		w.h.Spec.Stack.ProjectRoot = &missing
		if err := w.run(); err != nil {
			t.Fatal(err)
		}
		events := w.events()
		if len(events) != 2 || events[0] != "PERFORMING started 3" ||
			!strings.HasPrefix(events[1], "PERFORMING failed 4: The project root missing is not a directory of the checkout.") {
			t.Errorf("the reports are %q, want PERFORMING started, then failed for the project root", events)
		}
	})
}
