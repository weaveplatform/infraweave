package managedcloudplatform

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/fake"
)

// After a cleanup that destroyed a cloud's own worker cluster and then
// failed, which keeps the kubeconfigs, the diagnostics read nothing from
// the cluster: its API no longer answers, so every section would say it
// could not be read. The progress says why instead.
func TestUnitCleanupDiagnosticsSkipAWorkerClusterTheCleanupDestroyed(t *testing.T) {
	r := diagnosable(t)
	r.rewriteJournal(t, func(d *journal.Deployment) { d.CleanupSeconds = 120 })
	r.providers["azure"].Lag(fake.KindCluster, 1000)
	synctest.Test(t, func(t *testing.T) {
		_, err := r.down(t, DownOptions{})
		errorIs(t, err, ErrCleanup)
	})
	for _, cloud := range workerClouds {
		if _, err := os.Stat(filepath.Join(r.directory, cloud, KubeconfigFile)); err != nil {
			t.Fatalf("the failed cleanup left no kubeconfig for %s: %v", cloud, err)
		}
	}
	before := len(r.teardown.recorded())
	if err := r.diagnose(t); err != nil {
		t.Fatal(err)
	}
	if calls := r.teardown.recorded()[before:]; len(calls) != 0 {
		t.Errorf("the diagnostics ran kubectl against destroyed clusters: %q", calls)
	}
	files := r.evidenceFiles(t)
	for _, cloud := range workerClouds {
		if slices.Contains(files, cloud+"-kubernetes-cleanup.log") {
			t.Errorf("%s's destroyed cluster has cleanup diagnostics", cloud)
		}
		if want := "kubernetes: the cleanup destroyed the worker cluster; no cleanup diagnostics to read"; !strings.Contains(r.progress.String(), want) {
			t.Errorf("the progress lacks %q for %s:\n%s", want, cloud, r.progress.String())
		}
	}
}
