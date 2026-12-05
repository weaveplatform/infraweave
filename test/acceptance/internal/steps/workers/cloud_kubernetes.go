package workers

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/watch"
	"k8s.io/client-go/dynamic"
	kubecore "k8s.io/client-go/kubernetes/typed/core/v1"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/weaveplatform/infraweave/internal/agent/controller"
	executor "github.com/weaveplatform/infraweave/internal/agent/executor/kubernetes"
	"github.com/weaveplatform/infraweave/internal/platform/labcoverage"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

type cloudCluster struct {
	hosting deployment.WorkerHosting
	core    *kubecore.CoreV1Client
	objects dynamic.Interface
	streams executor.Streams
}

func newCloudCluster(hosting deployment.WorkerHosting) (cloudCluster, error) {
	if hosting.Execution == nil {
		return cloudCluster{}, fmt.Errorf("%w: the worker installation has no execution binding", harness.ErrStep)
	}
	config, err := clientcmd.BuildConfigFromFlags("", hosting.Execution.Kubeconfig)
	if err != nil {
		return cloudCluster{}, fmt.Errorf("read the run's Kubernetes configuration: %w", err)
	}
	core, err := kubecore.NewForConfig(config)
	if err != nil {
		return cloudCluster{}, fmt.Errorf("open the run's Kubernetes client: %w", err)
	}
	objects, err := dynamic.NewForConfig(config)
	if err != nil {
		return cloudCluster{}, fmt.Errorf("open the managed worker resource client: %w", err)
	}
	return cloudCluster{hosting: hosting, core: core, objects: objects, streams: executor.NewStreams(config, core.RESTClient())}, nil
}

const runnerSnapshotCommand = executor.BinaryDir + "/infraweave"

func (k cloudCluster) collectRunnerCoverage(ctx context.Context, target podExecution, directory string) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := k.checkSnapshotPod(ctx, target); err != nil {
		return err
	}
	var snapshot labcoverage.Buffer
	cmd := []string{runnerSnapshotCommand, "runner", "lab-coverage", "capture"}
	if err := k.streams.Exec(ctx, k.hosting.Namespace, target.name, executor.RunnerContainer, cmd, &snapshot, nil); err != nil {
		return fmt.Errorf("capture coverage from the run pod: %w", err)
	}
	if err := k.checkSnapshotPod(ctx, target); err != nil {
		return err
	}
	if err := labcoverage.Store(&snapshot, filepath.Join(directory, k.hosting.Provider)); err != nil {
		return fmt.Errorf("retain coverage from the run pod: %w", err)
	}
	cmd[len(cmd)-1] = "release"
	if err := k.streams.Exec(ctx, k.hosting.Namespace, target.name, executor.RunnerContainer, cmd, io.Discard, nil); err != nil {
		return fmt.Errorf("release the run after coverage collection: %w", err)
	}
	return nil
}

func (k cloudCluster) checkSnapshotPod(ctx context.Context, target podExecution) error {
	pod, err := k.core.Pods(k.hosting.Namespace).Get(ctx, target.name, metav1.GetOptions{})
	if err != nil {
		return fmt.Errorf("read the verified run pod for coverage: %w", err)
	}
	if string(pod.UID) != target.uid {
		return fmt.Errorf("%w: the verified run pod was replaced during coverage collection", harness.ErrStep)
	}
	return nil
}

func (k cloudCluster) waitPool(ctx context.Context) (string, error) {
	ns, err := k.core.Namespaces().Get(ctx, k.hosting.Namespace, metav1.GetOptions{})
	if err != nil {
		return "", fmt.Errorf("read the worker namespace: %w", err)
	}
	if string(ns.UID) != k.hosting.NamespaceUID {
		return "", fmt.Errorf("%w: the worker namespace was replaced", harness.ErrStep)
	}
	execution := k.hosting.Execution
	var poolID string
	err = deps.Eventually(ctx, "a registered slot of "+execution.PoolName, func(ctx context.Context) (bool, error) {
		obj, err := k.objects.Resource(controller.PoolResource).Namespace(ns.Name).Get(ctx, execution.PoolName, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		var pool controller.WorkerPool
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &pool); err != nil {
			return false, fmt.Errorf("%w: decode WorkerPool: %w", deps.ErrPermanent, err)
		}
		if string(pool.UID) != execution.PoolUID || pool.Spec.Mode != controller.Managed {
			return false, fmt.Errorf("%w: the WorkerPool was replaced or changed mode", deps.ErrPermanent)
		}
		poolID = pool.Status.PoolID
		return poolID != "" && pool.Status.ObservedGeneration == pool.Generation && pool.Status.Ready > 0, nil
	})
	if err != nil {
		return "", fmt.Errorf("wait for a managed worker: %w", err)
	}
	return poolID, nil
}

func (k cloudCluster) watchRuns(ctx context.Context) (watch.Interface, error) {
	pods := k.core.Pods(k.hosting.Namespace)
	options := metav1.ListOptions{LabelSelector: labels.Set{"app.kubernetes.io/managed-by": "infraweave-worker-controller"}.String()}
	state, err := pods.List(ctx, options)
	if err != nil {
		return nil, fmt.Errorf("read the worker Pod resource version: %w", err)
	}
	options.ResourceVersion = state.ResourceVersion
	handle, err := pods.Watch(ctx, options)
	if err != nil {
		return nil, fmt.Errorf("watch the worker Pods: %w", err)
	}
	return handle, nil
}

type podExecution struct {
	name   string
	uid    string
	worker string
}

func (k cloudCluster) claim(ctx context.Context, pods watch.Interface, run, pool string) (podExecution, error) {
	for {
		select {
		case <-ctx.Done():
			return podExecution{}, fmt.Errorf("observe the Pod for run %s: %w", run, ctx.Err())
		case event, ok := <-pods.ResultChan():
			if !ok || event.Type == watch.Error {
				return podExecution{}, fmt.Errorf("%w: the Pod watch ended before observing run %s", harness.ErrStep, run)
			}
			pod, ok := event.Object.(*corev1.Pod)
			if !ok || pod.Labels[executor.LabelRun] != run || !runnerStarted(pod) {
				continue
			}
			return k.verifyPod(ctx, pod, pool)
		}
	}
}

func runnerStarted(pod *corev1.Pod) bool {
	for _, status := range pod.Status.ContainerStatuses {
		if status.Name == executor.RunnerContainer && (status.State.Running != nil || status.State.Terminated != nil) {
			return true
		}
	}
	return false
}

func (k cloudCluster) verifyPod(ctx context.Context, pod *corev1.Pod, pool string) (podExecution, error) {
	owner := metav1.GetControllerOf(pod)
	workerID := pod.Labels[executor.LabelWorker]
	if owner == nil || owner.Kind != "Worker" || owner.APIVersion != controller.Group+"/"+controller.Version ||
		workerID == "" || pod.Namespace != k.hosting.Namespace || pod.UID == "" {
		return podExecution{}, fmt.Errorf("%w: the run Pod does not identify its worker and namespace", harness.ErrStep)
	}
	obj, err := k.objects.Resource(controller.WorkerResource).Namespace(pod.Namespace).Get(ctx, owner.Name, metav1.GetOptions{})
	if err != nil {
		return podExecution{}, fmt.Errorf("read the worker that owns the run Pod: %w", err)
	}
	var worker controller.Worker
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(obj.Object, &worker); err != nil {
		return podExecution{}, fmt.Errorf("decode the worker that owns the run Pod: %w", err)
	}
	if worker.UID != owner.UID || worker.Spec.PoolID != pool || worker.Spec.PoolUID != k.hosting.Execution.PoolUID || worker.Status.WorkerID != workerID {
		return podExecution{}, fmt.Errorf("%w: the run Pod's worker does not belong to the expected pool", harness.ErrStep)
	}
	for _, candidate := range pod.Spec.Containers {
		if candidate.Name == executor.RunnerContainer && candidate.Image == k.hosting.Execution.Image {
			return podExecution{name: pod.Name, uid: string(pod.UID), worker: workerID}, nil
		}
	}
	return podExecution{}, fmt.Errorf("%w: the run Pod uses a different runner image", harness.ErrStep)
}
