package workers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic/fake"

	"github.com/weaveplatform/infraweave/internal/agent/controller"
	executor "github.com/weaveplatform/infraweave/internal/agent/executor/kubernetes"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

func TestUnitCloudExecutionClaimsOnlyTheBoundWorkerPod(t *testing.T) {
	t.Parallel()
	image := "ghcr.io/weaveplatform/infraweave-runner-terraform@sha256:" + strings.Repeat("a", 64)
	worker := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": controller.Group + "/" + controller.Version,
		"kind":       "Worker",
		"metadata":   map[string]any{"name": "slot", "namespace": "workers", "uid": "slot-uid"},
		"spec":       map[string]any{"poolID": "server-pool", "poolUID": "pool-uid"},
		"status":     map[string]any{"workerID": "server-worker"},
	}}
	cluster := cloudCluster{
		hosting: deployment.WorkerHosting{Namespace: "workers", Execution: &deployment.WorkerExecution{PoolUID: "pool-uid", Image: image}},
		objects: fake.NewSimpleDynamicClient(runtime.NewScheme(), worker),
	}
	owned := true
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name: "run-pod", Namespace: "workers", UID: "pod-uid",
			Labels: map[string]string{executor.LabelRun: "wanted-run", executor.LabelWorker: "server-worker"},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: controller.Group + "/" + controller.Version, Kind: "Worker", Name: "slot", UID: "slot-uid",
				Controller: &owned,
			}},
		},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{Name: executor.RunnerContainer, Image: image}}},
		Status: corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{{
			Name: executor.RunnerContainer, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
		}}},
	}
	stream := watch.NewRaceFreeFake()
	t.Cleanup(stream.Stop)
	unrelated := pod.DeepCopy()
	unrelated.Labels[executor.LabelRun] = "different-run"
	unrelated.Name = "different-pod"
	stream.Add(unrelated)
	stream.Add(pod)
	got, err := cluster.claim(t.Context(), stream, "wanted-run", "server-pool")
	if err != nil || got != (podExecution{name: "run-pod", uid: "pod-uid", worker: "server-worker"}) {
		t.Fatalf("claimed %+v, %v", got, err)
	}
	if _, err := cluster.verifyPod(t.Context(), pod, "other-pool"); err == nil {
		t.Fatal("the proof accepted a Pod from another pool")
	}
	pod.Spec.Containers[0].Image = "ghcr.io/weaveplatform/infraweave-runner-terraform:latest"
	if _, err := cluster.verifyPod(t.Context(), pod, "server-pool"); err == nil {
		t.Fatal("the proof accepted a Pod with an unpinned runner image")
	}
}

func TestUnitCloudExecutionVerifiesStoredOutput(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		body string
		ok   bool
	}{
		{`{"version":4,"serial":0,"lineage":"fixture","outputs":{"capture":{"value":"infraweave-policy-capture"}}}`, true},
		{`{"version":4,"outputs":{"capture":{"value":"infraweave-policy-capture"}}}`, false},
		{`{"version":4,"serial":1,"lineage":"fixture","outputs":{"capture":{"value":"another run"}}}`, false},
	} {
		res := httptest.NewRecorder()
		_, _ = res.WriteString(tt.body)
		response := res.Result()
		err := assertCloudState(response)
		if closeErr := response.Body.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if response.StatusCode != http.StatusOK || (err == nil) != tt.ok {
			t.Fatalf("state %s: %v", tt.body, err)
		}
	}
}
