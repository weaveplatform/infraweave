package changed_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/changed"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testselection"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
)

const packagesFile = "test/lab/hosting-environments/local-machine/go-acceptance-packages.yaml"

// scheduledWorld is a world with the repository's own catalogue, in which
// nothing changed since the pass.
func scheduledWorld(t *testing.T) *world {
	t.Helper()
	c, err := capabilityprofile.Load()
	if err != nil {
		t.Fatal(err)
	}
	w := passing()
	w.catalog, w.goList, w.sel = c, storeList, &testselection.Selection{}
	return w
}

func scheduledSettings(run string) changed.Settings {
	return changed.Settings{Workflow: "nightly.yml", Job: "postgres-next", ScheduledRun: run}
}

// A scheduled run's inputs are what the capability profile files declare
// it to cover: its packages, its paths, its parallel job partitions and
// the declaring files themselves.
func TestUnitAScheduledRunReadsWhatItCoversFromTheFiles(t *testing.T) {
	for name, c := range map[string]struct {
		run  string
		edit func(*world)
		want string
	}{
		"nothing stress covers": {"stress", func(w *world) { w.changed = []string{"test/deps/images.go"} }, ""},
		"a stressed partition": {"stress", func(w *world) {
			w.sel.Features.ParallelJobPartitions = []testselection.Entry{{Name: "runs", Reasons: []string{"changed runs.feature"}}}
		}, "runs"},
		"another partition": {"stress", func(w *world) {
			w.sel.Features.ParallelJobPartitions = []testselection.Entry{{Name: "core", Reasons: []string{"changed core.feature"}}}
		}, ""},
		"the next major's image": {"postgres-next", func(w *world) { w.changed = []string{"test/deps/images.go"} }, "test/deps/images.go"},
		"a store package":        {"postgres-next", func(w *world) { w.changed = []string{"internal/store/pg/pg.go"} }, "internal/store/pg/pg.go"},
		"a release index reader": {"vendors-upstream", func(w *world) { w.changed = []string{"internal/platform/sql/sql.go"} }, "inputs of ./internal/vendors/internal/index"},
		"the declaration":        {"vendors-upstream", func(w *world) { w.changed = []string{packagesFile} }, packagesFile},
		"no catalogue":           {"stress", func(w *world) { w.catalogErr = errFake }, "what stress covers could not be read"},
	} {
		w := scheduledWorld(t)
		c.edit(w)
		d, err := changed.Run(t.Context(), scheduledSettings(c.run), w.tools())
		if got := strings.Join(d.Reasons, "; "); err != nil || d.Run != (c.want != "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %+v, %v; want a run naming %q", name, d, err, c.want)
		}
	}
}

// A scheduled run's files say what it covers, so a list, a capability
// profile or a commit status beside it is refused, as is an unknown run.
func TestUnitAScheduledRunRefusesOtherInputs(t *testing.T) {
	for name, edit := range map[string]func(*changed.Settings){
		"unknown":    func(s *changed.Settings) { s.ScheduledRun = "soak" },
		"packages":   func(s *changed.Settings) { s.Packages = []string{"./internal/..."} },
		"paths":      func(s *changed.Settings) { s.Paths = []string{"docs/"} },
		"partitions": func(s *changed.Settings) { s.ParallelJobPartitions = []string{"core"} },
		"capability profile": func(s *changed.Settings) {
			s.HostingEnvironment, s.CapabilityProfile = "local-machine", "policy-workflows"
		},
		"status context": func(s *changed.Settings) { s.Workflow, s.Job, s.StatusContext = "", "", statusContext },
	} {
		s := scheduledSettings("stress")
		edit(&s)
		if _, err := changed.Run(t.Context(), s, scheduledWorld(t).tools()); !errors.Is(err, changed.ErrSettings) {
			t.Errorf("%s: %v; want ErrSettings", name, err)
		}
	}
}
