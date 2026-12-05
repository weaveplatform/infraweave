package cloudplatform

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

func TestUnitReadReleasePinsWorkerDeployment(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	const publishedRevision = "0123456789abcdef0123456789abcdef01234567"
	const checkout = "1234567890abcdef1234567890abcdef12345678"
	hash := "sha256:" + strings.Repeat("a", 64)
	server := filepath.Join(dir, "server-image.json")
	if err := journal.WriteJSON(server, map[string]any{
		"schema": 1, "kind": "server-image", "revision": publishedRevision,
		"image": "ghcr.io/weaveplatform/infraweave@" + hash,
	}); err != nil {
		t.Fatal(err)
	}
	workers := filepath.Join(dir, "worker-artifacts.json")
	manifest := map[string]any{
		"schema": 1, "kind": "worker-artifacts", "revision": publishedRevision,
		"controller_image": "ghcr.io/weaveplatform/infraweave-worker@" + hash,
		"bootstrap_image":  "ghcr.io/weaveplatform/infraweave-worker@" + hash,
		"runner_images":    map[string]string{"terraform": "ghcr.io/weaveplatform/infraweave-runner-terraform@" + hash},
		"chart": chartArtifact{
			Source: "oci://ghcr.io/weaveplatform/charts/infraweave-workers", Version: "1.0.0",
			Digest: hash, SHA256: hash,
		},
	}
	if err := journal.WriteJSON(workers, manifest); err != nil {
		t.Fatal(err)
	}
	release, err := ReadRelease(checkout, workers, server)
	if err != nil {
		t.Fatal(err)
	}
	if release.moduleRevision != checkout || release.worker.Revision != publishedRevision {
		t.Fatal("checkout and publisher revisions were not retained independently")
	}
	input := Variables{
		"pools":     json.RawMessage(`[{"mode":"Managed","resource_name":"example","capacity":1,"credentials_ref":"worker-credentials"}]`),
		"namespace": json.RawMessage(`{"name":"workers","setup_owned":true}`),
	}
	got, err := release.workerInputs(input, "https://workers.example.invalid", "account-id", "space-id")
	if err != nil {
		t.Fatal(err)
	}
	for field, content := range map[string]string{
		"module_revision": checkout, "artifacts": publishedRevision, "server": "workers.example.invalid",
		"pools": `"account":"account-id"`,
	} {
		if !strings.Contains(string(got[field]), content) {
			t.Errorf("deployment %s = %s, missing %s", field, got[field], content)
		}
	}
	if strings.Contains(string(input["pools"]), "account") {
		t.Fatal("deployment changed the original preflight inputs")
	}
	hosting := fmt.Sprintf(`{
		"namespace":{"name":"workers","uid":"ns-uid","owned":true},
		"installation":{"chart_version":"1.0.0","chart_sha256":%q},
		"artifacts":{"module_revision":%q,"controller_image":%q,"bootstrap_image":%q,"runner_images":%s},
		"pools":[{"resource_name":"example","resource_uid":"pool-uid","mode":"Managed","requested_pool_id":null,
			"capacity":1,"credentials_ref":"worker-credentials"}]
	}`, strings.TrimPrefix(hash, "sha256:"), checkout, release.worker.ControllerImage, release.worker.BootstrapImage,
		fmt.Sprintf(`{"terraform":%q}`, release.worker.RunnerImages["terraform"]))
	attachment, err := release.attachWorker(json.RawMessage(hosting), got, "/private/kubeconfig")
	if err != nil || attachment.NamespaceUID != "ns-uid" || len(attachment.Pools) != 1 || attachment.Execution.PoolUID != "pool-uid" {
		t.Fatalf("attach worker = %+v, %v", attachment, err)
	}
	for _, changed := range []string{
		strings.Replace(hosting, "ns-uid", "", 1),
		strings.Replace(hosting, checkout, publishedRevision, 1),
		strings.Replace(hosting, `"capacity":1`, `"capacity":2`, 1),
	} {
		if _, err := release.attachWorker(json.RawMessage(changed), got, "/private/kubeconfig"); !errors.Is(err, ErrStage) {
			t.Fatalf("accepted changed hosting: %v", err)
		}
	}
	manifest["controller_image"] = "ghcr.io/weaveplatform/infraweave-worker:latest"
	if err := journal.WriteJSON(workers, manifest); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadRelease(checkout, workers, server); !errors.Is(err, ErrInputs) {
		t.Fatalf("accepted an unpinned worker image: %v", err)
	}
}
