package cloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/platform/labcoverage"
)

type controllerRecord struct {
	Namespace      string `json:"namespace"`
	NamespaceUID   string `json:"namespaceUid"`
	NamespaceOwned bool   `json:"namespaceOwned"`
	Release        string `json:"release"`
	Image          string `json:"image"`
}

func controllerJournal(raw json.RawMessage, revision string, expected workerArtifacts) (json.RawMessage, error) {
	var out workerAttachment
	if json.Unmarshal(raw, &out) != nil || out.Namespace.Owned == nil {
		return nil, fmt.Errorf("%w: coverage requires an installation from the recorded checkout", ErrStage)
	}
	if err := out.checkArtifacts(revision, expected); err != nil {
		return nil, err
	}
	target := controllerRecord{
		Namespace: out.Namespace.Name, NamespaceUID: out.Namespace.UID, NamespaceOwned: *out.Namespace.Owned,
		Release: out.Installation.Name, Image: out.Artifacts.ControllerImage,
	}
	if !target.valid() {
		return nil, fmt.Errorf("%w: coverage requires the deployed namespace and controller image", ErrStage)
	}
	entry, err := json.Marshal(target)
	if err != nil {
		return nil, fmt.Errorf("encode the coverage target: %w", err)
	}
	return entry, nil
}

func (t controllerRecord) valid() bool {
	return dnsLabel.MatchString(t.Namespace) && t.NamespaceUID != "" && dnsLabel.MatchString(t.Release) && imageDigest.MatchString(t.Image)
}

func (w WorkerStages) collectRuntimeCoverage(ctx context.Context, j *journal.Deployment, providers map[string]WorkerProvider) error {
	if !j.RuntimeCoverage {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(j.CleanupSeconds)*time.Second)
	defer cancel()
	root := filepath.Join(w.Directory, "coverage")
	clouds := slices.Sorted(maps.Keys(j.Clouds))
	var serverErr error
	var snapshots sync.WaitGroup
	// Start each source under the same deadline so an unreachable host or
	// cluster cannot consume another source's collection time.
	// Terraform can finish applying before the lab validates the host endpoint.
	if len(j.Clouds[j.Platform].Platform) != 0 {
		snapshots.Go(func() {
			serverErr = w.serverCoverage(ctx, j, filepath.Join(root, "server"))
		})
	}
	controllerErrs := make([]error, len(clouds))
	for i, cloud := range clouds {
		if j.Clouds[cloud].Stages[string(Deployment)] != "applied" {
			continue
		}
		snapshots.Go(func() {
			if err := w.controllerCoverage(ctx, j, cloud, providers[cloud], filepath.Join(root, cloud)); err != nil {
				controllerErrs[i] = fmt.Errorf("%s controller coverage: %w", cloud, err)
			}
		})
	}
	snapshots.Wait()
	return errors.Join(serverErr, errors.Join(controllerErrs...))
}

func (w WorkerStages) serverCoverage(ctx context.Context, j *journal.Deployment, directory string) error {
	if labcoverage.Present(directory) {
		return nil
	}
	var host platformRecord
	if json.Unmarshal(j.Clouds[j.Platform].Platform, &host) != nil || !httpsOrigin(host.PublicURL) {
		return fmt.Errorf("%w: server coverage requires the recorded HTTPS host", ErrStage)
	}
	root, err := w.State.Root(j.Platform, string(Host))
	if err != nil {
		return fmt.Errorf("select coverage recovery state: %w", err)
	}
	credential, err := root.LoadHostCredential(ctx)
	if err != nil {
		return fmt.Errorf("read server coverage credential: %w", err)
	}
	config := onboard.Config{
		Platform: onboard.Platform{PublicURL: host.PublicURL},
		Secrets:  onboard.Secrets{OperatorID: credential.ID, OperatorSecret: credential.Secret},
	}
	if err := onboard.CollectServerCoverage(ctx, config, directory); err != nil {
		return fmt.Errorf("collect deployed server coverage: %w", err)
	}
	return nil
}

func (w WorkerStages) controllerCoverage(ctx context.Context, j *journal.Deployment, cloud string, provider ClusterAccess, directory string) error {
	var target controllerRecord
	if json.Unmarshal(j.Clouds[cloud].Controller, &target) != nil || !target.valid() {
		return fmt.Errorf("%w: the run has no verified controller target", ErrStage)
	}
	client, err := w.kubeClient(ctx, j, cloud, provider)
	if err != nil {
		return err
	}
	namespace, err := client.Metadata(ctx, kube.Object{Name: target.Namespace})
	if err != nil {
		return fmt.Errorf("read coverage namespace: %w", err)
	}
	if namespace.UID != target.NamespaceUID || target.NamespaceOwned && namespace.Labels[journal.OwnerLabel] != j.Owner {
		return fmt.Errorf("%w: the coverage namespace was replaced", ErrStage)
	}
	pods, err := controllerPods(ctx, client, target)
	if err != nil {
		return err
	}
	for _, pod := range pods {
		if err := captureController(ctx, client, target, pod, filepath.Join(directory, pod.UID)); err != nil {
			return err
		}
	}
	return nil
}

type controllerPod struct {
	Metadata kube.ObjectMetadata `json:"metadata"`
	Spec     struct {
		Containers []struct {
			Name  string `json:"name"`
			Image string `json:"image"`
		} `json:"containers"`
	} `json:"spec"`
}

const controllerContainer = "worker-controller"

func controllerPods(ctx context.Context, client *kube.Kubectl, target controllerRecord) ([]kube.ObjectMetadata, error) {
	labels := "app.kubernetes.io/name=infraweave-workers,app.kubernetes.io/component=worker-controller,app.kubernetes.io/instance=" + target.Release
	out, err := client.Run(ctx, "--namespace", target.Namespace, "get", "pods", "--selector", labels, "-o", "json")
	if err != nil {
		return nil, fmt.Errorf("list controller pods: %w", err)
	}
	var response struct {
		Items []controllerPod `json:"items"`
	}
	if out.Failed() || json.Unmarshal([]byte(out.Stdout), &response) != nil || len(response.Items) == 0 {
		return nil, fmt.Errorf("%w: the expected controller pods were not found", ErrStage)
	}
	pods := make([]kube.ObjectMetadata, 0, len(response.Items))
	for _, pod := range response.Items {
		meta := pod.Metadata
		if !validPod(meta, target) || !slices.ContainsFunc(pod.Spec.Containers, func(c struct {
			Name  string `json:"name"`
			Image string `json:"image"`
		},
		) bool {
			return c.Name == controllerContainer && c.Image == target.Image
		}) {
			return nil, fmt.Errorf("%w: a controller pod does not match the recorded installation or image", ErrStage)
		}
		pods = append(pods, meta)
	}
	return pods, nil
}

func validPod(meta kube.ObjectMetadata, target controllerRecord) bool {
	return len(validation.IsDNS1123Subdomain(meta.Name)) == 0 && dnsLabel.MatchString(meta.UID) && meta.Namespace == target.Namespace &&
		meta.Labels["app.kubernetes.io/instance"] == target.Release && meta.Labels["app.kubernetes.io/component"] == controllerContainer
}

func captureController(ctx context.Context, client *kube.Kubectl, target controllerRecord, pod kube.ObjectMetadata, directory string) error {
	if labcoverage.Present(directory) {
		return nil
	}
	var data labcoverage.Buffer
	if err := client.CopyOutput(ctx, kube.Timeout, &data, "--namespace", target.Namespace, "exec", "pod/"+pod.Name,
		"--container", controllerContainer, "--", "/usr/local/bin/infraweave", "worker-controller", "lab-coverage"); err != nil {
		return fmt.Errorf("collect a controller pod's coverage: %w", err)
	}
	uid, err := client.Run(ctx, "--namespace", target.Namespace, "get", "pod", pod.Name, "-o", "jsonpath={.metadata.uid}")
	if err != nil || uid.Failed() || strings.TrimSpace(uid.Stdout) != pod.UID {
		return fmt.Errorf("%w: the controller pod changed during coverage collection", ErrStage)
	}
	if err := labcoverage.Store(&data, directory); err != nil {
		return fmt.Errorf("retain controller coverage: %w", err)
	}
	return nil
}
