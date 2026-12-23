package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/coverflush"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// What the aws hosting root's coverage run holds: the server tasks'
// sidecar, which uploads a task's coverage when it stops, and the
// inventory kind of the ECS cluster the tasks run in.
const (
	coverageSidecar = "coverage"
	clusterKind     = "ecs:cluster"
)

// How long FlushCoverage waits for one stopped task: to stop, its server
// and then its sidecar each within their stop timeouts, and for the
// service to run its desired count again, a replacement started and
// registered.
const (
	taskStopBound      = 5 * time.Minute
	serviceStableBound = 10 * time.Minute
)

// ErrCoverageDeployment is returned for a deployment whose platform
// output or inventory names no bucket, cluster or service.
var ErrCoverageDeployment = errors.New("the aws deployment names no coverage bucket, ECS cluster or ECS service")

// ErrCoverageNoTask is returned for a service that runs no task, so no
// server holds coverage to flush.
var ErrCoverageNoTask = errors.New("aws: the ECS service runs no task to flush")

// ErrCoverageLost is returned for a stopped task whose coverage sidecar
// did not exit 0, so its coverage may be missing from the bucket.
var ErrCoverageLost = errors.New("a server task's coverage sidecar did not upload")

// ErrCoverageObject is returned for an object below the coverage prefix
// that is not <host>/<coverage file>.
var ErrCoverageObject = errors.New("an object below the coverage prefix is no coverage file of a task")

// coverageTarget is where a deployment's coverage is: its region, ECS
// cluster and service, and bucket.
type coverageTarget struct {
	region, cluster, service, bucket string
}

// coverageTargetOf takes the service from the platform output, which names
// the server's: the inventory lists every service of the cluster, Dex's
// among them.
func coverageTargetOf(d provider.Deployment) (coverageTarget, error) {
	var platform struct {
		Service string `json:"service"`
		Bucket  struct {
			Name   string `json:"name"`
			Region string `json:"region"`
		} `json:"bucket"`
	}
	if err := json.Unmarshal(d.Platform, &platform); err != nil {
		return coverageTarget{}, fmt.Errorf("%w: the platform output: %w", ErrCoverageDeployment, err)
	}
	t := coverageTarget{region: d.Identifiers[RegionKey], service: platform.Service, bucket: platform.Bucket.Name}
	for _, raw := range d.Inventory {
		var e struct {
			Kind string `json:"kind"`
			ID   string `json:"id"`
		}
		if json.Unmarshal(raw, &e) == nil && e.Kind == clusterKind {
			t.cluster = e.ID
		}
	}
	if t.region == "" || t.bucket == "" || t.cluster == "" || t.service == "" {
		return coverageTarget{}, ErrCoverageDeployment
	}
	return t, nil
}

// serviceName is the service's name: the last segment of its ARN, which
// list-tasks filters by.
func (t coverageTarget) serviceName() string { return path.Base(t.service) }

// FlushCoverage stops the deployment's running server tasks one at a
// time. Each writes its counters as it exits and its sidecar uploads them;
// after each, FlushCoverage waits for the task to be STOPPED with its
// sidecar exited 0, then for the service to run its desired count again,
// so the platform keeps answering. A zero Deployment is wired: it returns
// nil without reaching the cloud.
func (p *Provider) FlushCoverage(ctx context.Context, d provider.Deployment) error {
	if d.IsZero() {
		return nil
	}
	t, err := coverageTargetOf(d)
	if err != nil {
		return err
	}
	var listed struct {
		TaskArns []string `json:"taskArns"`
	}
	if err := p.aws(ctx, &listed, t.region, "ecs", "list-tasks", "--cluster", t.cluster,
		"--service-name", t.serviceName(), "--desired-status", "RUNNING"); err != nil {
		return err
	}
	if len(listed.TaskArns) == 0 {
		return ErrCoverageNoTask
	}
	for _, task := range listed.TaskArns {
		var stopped json.RawMessage
		if err := p.aws(ctx, &stopped, t.region, "ecs", "stop-task", "--cluster", t.cluster, "--task", task,
			"--reason", "infraweave-lab: flush the server's coverage"); err != nil {
			return err
		}
		if err := p.taskStopped(ctx, t, task); err != nil {
			return err
		}
		if err := p.serviceStable(ctx, t); err != nil {
			return err
		}
	}
	return nil
}

// taskStopped waits until task is STOPPED and fails unless its coverage
// sidecar exited 0.
func (p *Provider) taskStopped(ctx context.Context, t coverageTarget, task string) error {
	ctx, cancel := context.WithTimeout(ctx, taskStopBound)
	defer cancel()
	var exit *int
	err := p.until(ctx, func() (bool, error) {
		var described struct {
			Tasks []struct {
				LastStatus string `json:"lastStatus"`
				Containers []struct {
					Name     string `json:"name"`
					ExitCode *int   `json:"exitCode"`
				} `json:"containers"`
			} `json:"tasks"`
		}
		if err := p.aws(ctx, &described, t.region, "ecs", "describe-tasks", "--cluster", t.cluster, "--tasks", task); err != nil {
			return false, err
		}
		if len(described.Tasks) != 1 || described.Tasks[0].LastStatus != "STOPPED" {
			return false, nil
		}
		for _, c := range described.Tasks[0].Containers {
			if c.Name == coverageSidecar {
				exit = c.ExitCode
			}
		}
		return true, nil
	})
	if err != nil {
		return fmt.Errorf("aws: a stopped server task: %w", err)
	}
	if exit == nil || *exit != 0 {
		return ErrCoverageLost
	}
	return nil
}

// serviceStable waits until the service runs its desired count, with one
// deployment and nothing pending.
func (p *Provider) serviceStable(ctx context.Context, t coverageTarget) error {
	ctx, cancel := context.WithTimeout(ctx, serviceStableBound)
	defer cancel()
	err := p.until(ctx, func() (bool, error) {
		var described struct {
			Services []struct {
				DesiredCount int               `json:"desiredCount"`
				RunningCount int               `json:"runningCount"`
				PendingCount int               `json:"pendingCount"`
				Deployments  []json.RawMessage `json:"deployments"`
			} `json:"services"`
		}
		if err := p.aws(ctx, &described, t.region, "ecs", "describe-services", "--cluster", t.cluster, "--services", t.service); err != nil {
			return false, err
		}
		if len(described.Services) != 1 {
			return false, fmt.Errorf("%w: aws ecs describe-services found no service", provider.ErrUnavailable)
		}
		s := described.Services[0]
		return s.DesiredCount > 0 && s.RunningCount == s.DesiredCount && s.PendingCount == 0 && len(s.Deployments) == 1, nil
	})
	if err != nil {
		return fmt.Errorf("aws: the ECS service after a flush: %w", err)
	}
	return nil
}

// FetchCoverage downloads every object below provider.CoveragePrefix in
// the deployment's bucket, coverage/<task host name>/<file>, to
// dir/<task host name>/<file>, and deletes each once it is written. It
// refuses an object that is not a coverage file of one host. The object
// keys stay out of every error: they name the tasks' private addresses.
func (p *Provider) FetchCoverage(ctx context.Context, d provider.Deployment, dir string) error {
	t, err := coverageTargetOf(d)
	if err != nil {
		return err
	}
	var listed struct {
		Contents []struct {
			Key string `json:"Key"` //nolint:tagliatelle // S3's own key
		} `json:"Contents"` //nolint:tagliatelle // S3's own key
	}
	if _, err := p.read(ctx, &listed, t.region, nil, "s3api", "list-objects-v2", "--bucket", t.bucket, "--prefix", provider.CoveragePrefix+"/"); err != nil {
		return err
	}
	for _, o := range listed.Contents {
		host, name, ok := strings.Cut(strings.TrimPrefix(o.Key, provider.CoveragePrefix+"/"), "/")
		if !ok || host == "" || host == "." || host == ".." || strings.ContainsAny(host, `\`) || !coverflush.CoverageFile(name) {
			return ErrCoverageObject
		}
		body, _, err := p.cli.Run(ctx, "aws", "s3", "cp", "s3://"+t.bucket+"/"+o.Key, "-", "--region", t.region, "--only-show-errors")
		if err != nil {
			return fmt.Errorf("%w: aws s3 cp: %w", provider.ErrUnavailable, err)
		}
		if err := os.MkdirAll(filepath.Join(dir, host), 0o750); err != nil {
			return fmt.Errorf("aws: coverage: %w", err)
		}
		if err := os.WriteFile(filepath.Join(dir, host, name), body, 0o600); err != nil {
			return fmt.Errorf("aws: coverage: %w", err)
		}
		var deleted json.RawMessage
		if _, err := p.read(ctx, &deleted, t.region, nil, "s3api", "delete-object", "--bucket", t.bucket, "--key", o.Key); err != nil {
			return err
		}
	}
	return nil
}
