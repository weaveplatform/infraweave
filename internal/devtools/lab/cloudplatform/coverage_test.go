package cloudplatform

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/platform/labcoverage"
)

func TestUnitWorkerCoverageRetainsOnlyTheRecordedControllersSnapshot(t *testing.T) {
	t.Parallel()
	const (
		namespace    = "test-workers"
		namespaceUID = "namespace-uid"
		release      = "test-installation"
		podName      = "controller-0"
		podUID       = "pod-uid"
		archiveHash  = "0123456789abcdef0123456789abcdef"
	)
	image := "ghcr.io/weaveplatform/infraweave-worker@sha256:" + strings.Repeat("b", 64)
	revision := strings.Repeat("a", 40)
	owner := journal.NewOwner()
	attachment := json.RawMessage(fmt.Sprintf(`{
	  "namespace":{"name":%q,"uid":%q,"owned":true},
	  "installation":{"release_name":%q},
	  "artifacts":{"module_revision":%q,"controller_image":%q}
	}`, namespace, namespaceUID, release, revision, image))
	expected := workerArtifacts{ControllerImage: image}
	target, err := controllerJournal(attachment, revision, expected)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := controllerJournal(attachment, strings.Repeat("c", 40), expected); err == nil {
		t.Fatal("recorded coverage target for a different checkout")
	}
	cluster, err := json.Marshal(clusterRecord{
		Name: "test-cluster", Endpoint: "https://cluster.example.test",
		Certificate: "-----BEGIN CERTIFICATE-----\nZmFrZQ==\n-----END CERTIFICATE-----\n",
	})
	if err != nil {
		t.Fatal(err)
	}
	entry := &journal.Cloud{Controller: target, Cluster: cluster, Stages: map[string]string{
		string(Cluster): "applied", string(Deployment): "applied", string(Host): "applied",
	}}
	value := &journal.Deployment{
		Owner: owner, Revision: revision, Platform: "aws", RuntimeCoverage: true, CleanupSeconds: 10,
		Clouds: map[string]*journal.Cloud{
			"aws":    entry,
			"google": {Stages: map[string]string{string(Deployment): "destroyed"}},
		},
	}
	archive := testCoverageArchive(t, "covmeta."+archiveHash, "covcounters."+archiveHash+".1.2")
	for _, tc := range []struct {
		name, nsUID, image, finalUID, data, problem string
		execs                                       int
	}{
		{name: "recorded pod", nsUID: namespaceUID, image: image, finalUID: podUID, data: archive, execs: 1},
		{name: "replaced namespace", nsUID: "foreign", image: image, problem: "namespace was replaced"},
		{name: "different image", nsUID: namespaceUID, image: "other-image", problem: "does not match the recorded"},
		{name: "replaced pod", nsUID: namespaceUID, image: image, finalUID: "foreign", data: archive, problem: "pod changed", execs: 1},
		{name: "incomplete archive", nsUID: namespaceUID, image: image, finalUID: podUID, problem: "retain controller coverage", execs: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var execs int
			fake := &setupRunner{answer: func(spec command.Spec, _ []byte) (string, error) {
				switch args := strings.Join(spec.Args[2:], " "); {
				case strings.HasPrefix(args, "get namespace "+namespace+" "):
					return fmt.Sprintf(`[{"name":%q,"uid":%q,"resourceVersion":"1","labels":{%q:%q}}]`,
						namespace, tc.nsUID, journal.OwnerLabel, owner), nil
				case strings.HasPrefix(args, "--namespace "+namespace+" get pods --selector "):
					return fmt.Sprintf(`{"items":[{"metadata":{"name":%q,"namespace":%q,"uid":%q,"labels":{
						"app.kubernetes.io/instance":%q,"app.kubernetes.io/component":"worker-controller"}},
						"spec":{"containers":[{"name":"worker-controller","image":%q}]}}]}`,
						podName, namespace, podUID, release, tc.image), nil
				case args == "--namespace "+namespace+" exec pod/"+podName+" --container worker-controller -- /usr/local/bin/infraweave worker-controller lab-coverage":
					execs++
					return tc.data, nil
				case args == "--namespace "+namespace+" get pod "+podName+" -o jsonpath={.metadata.uid}":
					return tc.finalUID + "\n", nil
				default:
					return "", fmt.Errorf("unexpected coverage command %q", args)
				}
			}}
			dir := t.TempDir()
			snapshots := filepath.Join(dir, "coverage")
			if err := labcoverage.Store(strings.NewReader(archive), filepath.Join(snapshots, "server")); err != nil {
				t.Fatal(err)
			}
			stages := WorkerStages{Directory: dir, Revision: revision, Runner: fake}
			providers := map[string]WorkerProvider{"aws": &recoveryWorkerProvider{}}
			err := stages.collectRuntimeCoverage(t.Context(), value, providers)
			present := labcoverage.Present(filepath.Join(snapshots, "aws", podUID))
			if tc.problem != "" {
				if err == nil || !strings.Contains(err.Error(), tc.problem) || present {
					t.Fatalf("expected %q without a saved snapshot, got %v, present %t", tc.problem, err, present)
				}
			} else {
				if err != nil || !present {
					t.Fatalf("coverage from the recorded pod was not saved: %v", err)
				}
				if err := stages.collectRuntimeCoverage(t.Context(), value, providers); err != nil {
					t.Fatalf("resuming coverage collection failed: %v", err)
				}
			}
			if execs != tc.execs {
				t.Errorf("called kubectl exec %d times, want %d", execs, tc.execs)
			}
		})
	}
}

func testCoverageArchive(t *testing.T, files ...string) string {
	t.Helper()
	var stream bytes.Buffer
	tarball := tar.NewWriter(&stream)
	for _, file := range files {
		if err := tarball.WriteHeader(&tar.Header{Name: file, Mode: 0o600, Size: 1}); err != nil {
			t.Fatal(err)
		}
		if _, err := tarball.Write([]byte{1}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tarball.Close(); err != nil {
		t.Fatal(err)
	}
	return stream.String()
}

type testClusterCredential struct{}

func (testClusterCredential) CheckIdentity(context.Context, map[string]string) error { return nil }

func (testClusterCredential) ClusterCredential(map[string]string, string) kube.Credential {
	return kube.Credential{Command: "test-credential"}
}
