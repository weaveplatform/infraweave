package localk3scluster_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localk3scluster"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

func controlsOn(t *testing.T, h *host) *localk3scluster.Controls {
	t.Helper()
	ownerOnly(t)
	p, c := h.platform(t)
	c.Bound = 200 * time.Millisecond
	r, _ := newRun(t)
	return &localk3scluster.Controls{
		Platform: p, Cluster: c, Suite: kubernetesSuite(t), Directory: t.TempDir(), Progress: r.Progress,
		Revision: "0123456789abcdef0123456789abcdef01234567", Dirty: true,
	}
}

// record is the controls.json c wrote.
func record(t *testing.T, c *localk3scluster.Controls) localk3scluster.Record {
	t.Helper()
	var r localk3scluster.Record
	if err := journal.ReadJSON(filepath.Join(c.Directory, localk3scluster.ControlsFile), &r); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestUnitTheFailureControlsPassOnTwoOwnedClusters(t *testing.T) {
	h := newHost(t)
	c := controlsOn(t, h)
	rec, err := c.Run(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		localk3scluster.ControlAttached, localk3scluster.ControlForeignRefused, localk3scluster.ControlForeignJournal,
		localk3scluster.ControlPaused, localk3scluster.ControlRecovered, localk3scluster.ControlRepeated,
	}
	if !rec.Passed || !slices.Equal(rec.Controls, want) || rec.Revision == "" || !rec.Dirty || len(rec.Cleanup) != 2 {
		t.Fatalf("record %+v", rec)
	}
	for _, cleanup := range rec.Cleanup {
		if !cleanup.Passed {
			t.Errorf("cleanup %+v", cleanup)
		}
	}
	if written := record(t, c); !written.Passed || !slices.Equal(written.Controls, want) {
		t.Errorf("controls.json %+v", written)
	}
	if h.labelled() {
		t.Error("a container still carries an owner label")
	}
	verbs := h.verbs()
	if !slices.Contains(verbs, "docker pause") || !slices.Contains(verbs, "docker unpause") {
		t.Errorf("the cluster was never paused and resumed: %v", verbs)
	}
	for _, name := range localk3scluster.Invocations {
		journalFile := filepath.Join(c.Directory, name, journal.File)
		if _, err := os.Stat(journalFile); err != nil {
			t.Errorf("%s: %v", journalFile, err)
		}
	}
	raw, err := repofiles.Read(t, filepath.Join(c.Directory, localk3scluster.ControlsFile))
	if err != nil || strings.Contains(string(raw), "PRIVATE KEY") || strings.Contains(string(raw), "client-key-data") {
		t.Errorf("controls.json holds private material or cannot be read: %v", err)
	}
}

func TestUnitAFailedControlStillDestroysBothOwners(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*host)
		want   string
		passed int
	}{
		{"a paused cluster that still attaches", func(h *host) { h.pauseIgnored = true }, localk3scluster.ControlPaused, 3},
		{"a cleanup that fails otherwise than by refusing the owner", func(h *host) {
			h.fail, h.failAt = "terraform show", 4
		}, "otherwise than by refusing the state's owner", 2},
		{"the second owner never provisioned", func(h *host) { h.fail, h.failAt = "terraform apply", 2 }, "up b", 0},
		{"an owner whose deployment does not verify", func(h *host) { h.fail, h.failAt = "terraform show", 1 }, "does not verify", 0},
		{"an owner that no longer verifies after the foreign manifest", func(h *host) { h.fail, h.failAt = "terraform show", 3 }, "does not verify", 1},
		{"an owner that no longer verifies after the foreign journal", func(h *host) { h.fail, h.failAt = "terraform show", 6 }, "does not verify", 2},
		{"a recovered cluster that does not verify", func(h *host) { h.fail, h.failAt = "terraform show", 8 }, "does not verify", 4},
		{"a second owner lost to the first's cleanup", func(h *host) { h.fail, h.failAt = "terraform show", 10 }, "does not verify", 5},
		{"a foreign manifest that cannot be written", func(h *host) {
			h.onCall = func(verb string) {
				h.mu.Lock()
				defer h.mu.Unlock()
				if verb == "terraform show" && h.seen[verb] == 2 {
					for dir := range h.deployments {
						if filepath.Base(dir) == "a" {
							_ = os.Mkdir(filepath.Join(dir, localk3scluster.ForeignManifestFile), 0o700)
						}
					}
				}
			}
		}, localk3scluster.ForeignManifestFile, 1},
		{"a cluster that cannot be paused", func(h *host) { h.fail = "docker pause" }, "docker pause", 3},
		{"a cluster that cannot be resumed", func(h *host) { h.fail = "docker unpause" }, "docker unpause", 3},
		{"a resumed cluster that never becomes ready", func(h *host) {
			h.onCall = func(verb string) {
				if verb == "docker unpause" {
					h.mu.Lock()
					h.notReady = true
					h.mu.Unlock()
				}
			}
		}, "the last check failed", 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHost(t)
			tc.change(h)
			c := controlsOn(t, h)
			rec, err := c.Run(t.Context())
			if err == nil || rec.Passed || !strings.Contains(err.Error(), tc.want) || len(rec.Controls) != tc.passed {
				t.Fatalf("Run = %+v, %v; want %q after %d controls", rec, err, tc.want, tc.passed)
			}
			if written := record(t, c); written.Passed || !strings.Contains(written.Error, tc.want) {
				t.Errorf("controls.json %+v", written)
			}
			if h.labelled() {
				t.Error("a container still carries an owner label")
			}
		})
	}
}

func TestUnitAnInterruptedControlRunStillDestroysBothOwners(t *testing.T) {
	h := newHost(t)
	c := controlsOn(t, h)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	h.onCall = func(verb string) {
		if verb == "docker pause" {
			cancel()
		}
	}
	rec, err := c.Run(ctx)
	if !errors.Is(err, context.Canceled) || rec.Passed || len(rec.Cleanup) != 2 {
		t.Fatalf("Run = %+v, %v", rec, err)
	}
	if h.labelled() {
		t.Error("a container still carries an owner label")
	}
}

func TestUnitAFailedFinalCleanupRetainsTheJournals(t *testing.T) {
	h := newHost(t)
	h.remain = true
	c := controlsOn(t, h)
	rec, err := c.Run(t.Context())
	if !errors.Is(err, localk3scluster.ErrCleanup) || !errors.Is(err, localk3scluster.ErrControls) || rec.Passed {
		t.Fatalf("Run = %+v, %v", rec, err)
	}
	for _, name := range localk3scluster.Invocations {
		if _, err := os.Stat(filepath.Join(c.Directory, name, journal.File)); err != nil {
			t.Errorf("journal %s: %v", name, err)
		}
	}
}

func TestUnitControlsRefuseWhatTheyCannotProvision(t *testing.T) {
	h := newHost(t)
	c := controlsOn(t, h)
	h.fail = "terraform version"
	if _, err := c.Run(t.Context()); !errors.Is(err, localdockerservices.ErrPrerequisite) {
		t.Errorf("Run = %v", err)
	}
	h.fail = ""
	if err := os.Mkdir(filepath.Join(c.Directory, localk3scluster.Invocations[0]), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Run(t.Context()); err == nil || !strings.Contains(err.Error(), "invocation a") {
		t.Errorf("Run in a used directory = %v", err)
	}
	c.Directory = filepath.Join(t.TempDir(), "missing")
	if _, err := c.Run(t.Context()); err == nil {
		t.Error("Run without its directory passed")
	}
}

func TestUnitAForeignManifestNeverAttaches(t *testing.T) {
	ownerOnly(t)
	h := newHost(t)
	p, _ := h.platform(t)
	r, _ := newRun(t)
	j, err := p.Up(t.Context(), r)
	if err != nil {
		t.Fatal(err)
	}
	d, err := p.Attach(t.Context(), r, j)
	if err != nil {
		t.Fatal(err)
	}
	if err := deployment.Verify(t.Context(), &d, p.DockerCommand); err != nil {
		t.Fatalf("the owner's own manifest: %v", err)
	}
	d.Owner = journal.NewOwner()
	if err := deployment.Verify(t.Context(), &d, p.DockerCommand); !errors.Is(err, deployment.ErrManifest) {
		t.Errorf("a manifest naming another owner: %v", err)
	}
}
