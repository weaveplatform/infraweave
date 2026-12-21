package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
)

// WorkerPoolResource is the WorkerPool resource kubectl names.
const WorkerPoolResource = "workerpools.workers.infraweave.io"

// CleanupFinalizer is the finalizer the worker controller keeps on a
// WorkerPool until its workers and remote pool are gone.
const CleanupFinalizer = "workers.infraweave.io/cleanup"

// ErrWorkerPools is a namespace's WorkerPools or Helm releases that
// kubectl answered but could not read, delete or patch.
var ErrWorkerPools = errors.New("the WorkerPools")

// HeldPool is a WorkerPool that is still present, and what its
// Terminating condition says, empty while it reports none.
type HeldPool struct {
	Name        string
	Terminating string
}

// PoolRelease is the namespace whose WorkerPools are released and the
// bound on the wait.
type PoolRelease struct {
	// Where names the cluster in the lines, such as a cloud.
	Where     string
	Namespace string
	Bound     time.Duration
	// Progress prints the wait's lines; nil prints none.
	Progress *evidence.Progress
}

// HelmReleases names the Helm releases whose storage Secrets namespace
// holds, read from the Secrets' names (secret/sh.helm.release.v1.<release>.v<revision>),
// so no Secret is read.
func (k *Kubectl) HelmReleases(ctx context.Context, namespace string) ([]string, error) {
	out, err := k.Run(ctx, "get", "secrets", "--namespace", namespace, "--selector", "owner=helm", "-o", "name")
	if err != nil {
		return nil, err
	}
	if out.Failed() {
		return nil, fmt.Errorf("%w: the Helm releases of namespace %s could not be read", ErrWorkerPools, namespace)
	}
	var names []string
	for line := range strings.Lines(out.Stdout) {
		stored, ok := strings.CutPrefix(strings.TrimSpace(line), "secret/sh.helm.release.v1.")
		i := strings.LastIndex(stored, ".v")
		if !ok || i <= 0 || slices.Contains(names, stored[:i]) {
			continue
		}
		names = append(names, stored[:i])
	}
	return names, nil
}

// WorkerPools reads namespace's WorkerPools; a cluster without the
// WorkerPool resource holds none.
func (k *Kubectl) WorkerPools(ctx context.Context, namespace string) ([]HeldPool, error) {
	out, err := k.Run(ctx, "get", WorkerPoolResource, "--namespace", namespace, "-o", "json")
	if err != nil {
		return nil, err
	}
	if out.Failed() {
		if strings.Contains(out.Stderr, "the server doesn't have a resource type") {
			return nil, nil
		}
		return nil, fmt.Errorf("%w: those of namespace %s could not be read", ErrWorkerPools, namespace)
	}
	if strings.TrimSpace(out.Stdout) == "" {
		return nil, nil
	}
	var list struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Status struct {
				Conditions []struct {
					Type    string `json:"type"`
					Reason  string `json:"reason"`
					Message string `json:"message"`
				} `json:"conditions"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(out.Stdout), &list); err != nil {
		return nil, fmt.Errorf("the WorkerPools of namespace %s: %w", namespace, err)
	}
	pools := make([]HeldPool, 0, len(list.Items))
	for _, item := range list.Items {
		pool := HeldPool{Name: item.Metadata.Name}
		for _, c := range item.Status.Conditions {
			if c.Type == "Terminating" {
				pool.Terminating = c.Reason + ": " + c.Message
			}
		}
		pools = append(pools, pool)
	}
	return pools, nil
}

// ReleasePools deletes namespace's WorkerPools and waits up to its bound
// for them to go, printing each one's Terminating condition once a
// minute, and answers those that remain. It runs while the controller
// still does: deleting the namespace first ends the controller with the
// pools, and no replica is left to release their finalizers.
func (k *Kubectl) ReleasePools(ctx context.Context, r PoolRelease) ([]HeldPool, error) {
	line := func(message string) {
		if r.Progress != nil {
			r.Progress.Line(r.Where, "setup: "+message)
		}
	}
	pools, err := k.WorkerPools(ctx, r.Namespace)
	if err != nil || len(pools) == 0 {
		return nil, err
	}
	line("deleting WorkerPools " + names(pools) + " while their controller runs")
	deleted, err := k.Run(ctx, "delete", WorkerPoolResource, "--all", "--namespace", r.Namespace, "--wait=false")
	if err != nil {
		return nil, err
	}
	if deleted.Failed() {
		return nil, fmt.Errorf("%w: those of namespace %s could not be deleted", ErrWorkerPools, r.Namespace)
	}
	started := time.Now()
	reported := started
	for {
		if pools, err = k.WorkerPools(ctx, r.Namespace); err != nil {
			return nil, err
		}
		if len(pools) == 0 {
			line("WorkerPools released in " + evidence.Duration(time.Since(started)))
			return nil, nil
		}
		now := time.Now()
		if now.Sub(started) >= r.Bound {
			line("WorkerPools still held after " + evidence.Duration(r.Bound) + ": " + held(pools))
			return pools, nil
		}
		if now.Sub(reported) >= NamespaceReport {
			reported = now
			line("WorkerPools still terminating after " + evidence.Duration(now.Sub(started)) + ": " + held(pools))
		}
		if err := sleep(ctx, NamespacePoll); err != nil {
			return nil, fmt.Errorf("wait for the WorkerPools of namespace %s: %w", r.Namespace, err)
		}
	}
}

// RemoveCleanupFinalizer removes CleanupFinalizer from the WorkerPool
// name in namespace, conditional on the finalizers it read, so a pool
// whose finalizers changed meanwhile is read again rather than
// overwritten. A pool already gone succeeds.
func (k *Kubectl) RemoveCleanupFinalizer(ctx context.Context, namespace, name string) error {
	out, err := k.Run(ctx, "get", WorkerPoolResource, name, "--namespace", namespace, "--ignore-not-found",
		"-o", "jsonpath={.metadata.finalizers}")
	if err != nil {
		return err
	}
	if out.Failed() {
		return fmt.Errorf("%w: %s/%s could not be read", ErrWorkerPools, namespace, name)
	}
	var finalizers []string
	if text := strings.TrimSpace(out.Stdout); text != "" {
		if err := json.Unmarshal([]byte(text), &finalizers); err != nil {
			return fmt.Errorf("WorkerPool %s/%s's finalizers: %w", namespace, name, err)
		}
	}
	if !slices.Contains(finalizers, CleanupFinalizer) {
		return nil
	}
	kept := slices.DeleteFunc(slices.Clone(finalizers), func(f string) bool { return f == CleanupFinalizer })
	patch, err := json.Marshal([]map[string]any{
		{"op": "test", "path": "/metadata/finalizers", "value": finalizers},
		{"op": "replace", "path": "/metadata/finalizers", "value": kept},
	})
	if err != nil {
		return fmt.Errorf("WorkerPool %s/%s: %w", namespace, name, err)
	}
	patched, err := k.Run(ctx, "patch", WorkerPoolResource, name, "--namespace", namespace, "--type=json", "-p", string(patch))
	if err != nil {
		return err
	}
	if patched.Failed() {
		return fmt.Errorf("%w: the %s finalizer of %s/%s could not be removed", ErrWorkerPools, CleanupFinalizer, namespace, name)
	}
	return nil
}

func names(pools []HeldPool) string {
	out := make([]string, 0, len(pools))
	for _, p := range pools {
		out = append(out, p.Name)
	}
	return strings.Join(out, ", ")
}

func held(pools []HeldPool) string {
	out := make([]string, 0, len(pools))
	for _, p := range pools {
		state := p.Terminating
		if state == "" {
			state = "no Terminating condition"
		}
		out = append(out, p.Name+" ("+state+")")
	}
	return strings.Join(out, "; ")
}
