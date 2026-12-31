package gcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/coverflush"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// What the gcp hosting root's coverage run holds: the server container the
// collection sets the generation of, and the variable whose change starts
// a new revision.
const (
	serverContainer    = "infraweave"
	generationVariable = "COVERAGE_GENERATION"
	minScaleAnnotation = "autoscaling.knative.dev/minScale"
)

// How long FlushCoverage waits: for the new revision to start, pass its
// startup probe and take all traffic; for the old revision to be deleted;
// and for each old instance's coverage, which its sidecar uploads within
// Cloud Run's ten seconds from SIGTERM to SIGKILL.
const (
	revisionBound = 10 * time.Minute
	drainBound    = 5 * time.Minute
	uploadBound   = 2 * time.Minute
)

// noObjects is what gcloud storage reports for a listing that matched
// nothing, and revisionGone what gcloud run reports for a revision that
// does not exist.
var (
	noObjects    = []string{"matched no objects"}
	revisionGone = []string{"Cannot find revision", "NOT_FOUND", "Not found"}
)

var (
	serviceID   = regexp.MustCompile(`^projects/([a-z][a-z0-9-]{4,28}[a-z0-9])/locations/([a-z]+-[a-z]+[0-9]+)/services/([a-z]([-a-z0-9]{0,61}[a-z0-9])?)$`)
	bucketName  = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{1,220}[a-z0-9]$`)
	revisionRef = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,61}[a-z0-9])?$`)
)

// ErrCoverageDeployment is returned for a deployment whose platform
// output names no Cloud Run service of the project, or no bucket.
var ErrCoverageDeployment = errors.New("the gcp deployment names no Cloud Run service of its project or no bucket")

// ErrCoverageRevision is returned for a service that reports no ready
// revision to replace.
var ErrCoverageRevision = errors.New("gcp: the Cloud Run service has no ready revision")

// ErrCoverageLost is returned when the replaced instances' counters do not
// all reach the bucket, so their coverage is missing.
var ErrCoverageLost = errors.New("gcp: the replaced instances' coverage did not reach the bucket")

// ErrCoverageObject is returned for an object below the coverage prefix
// that is not <host>/<coverage file>.
var ErrCoverageObject = errors.New("an object below the coverage prefix is no coverage file of an instance")

// coverageTarget is where a deployment's coverage is: the Cloud Run
// service by project, region and name, and the bucket.
type coverageTarget struct {
	project, region, service, bucket string
}

func coverageTargetOf(d provider.Deployment) (coverageTarget, error) {
	var platform struct {
		Service string `json:"service"`
		Bucket  string `json:"bucket"`
	}
	if err := json.Unmarshal(d.Platform, &platform); err != nil {
		return coverageTarget{}, fmt.Errorf("%w: the platform output: %w", ErrCoverageDeployment, err)
	}
	m := serviceID.FindStringSubmatch(platform.Service)
	if m == nil || m[1] != d.Identifiers[ProjectIDKey] || !bucketName.MatchString(platform.Bucket) {
		return coverageTarget{}, ErrCoverageDeployment
	}
	return coverageTarget{project: m[1], region: m[2], service: m[3], bucket: platform.Bucket}, nil
}

// at are the arguments that place a command in the service's region and
// project.
func (t coverageTarget) at() []string {
	return []string{"--region", t.region, "--project", t.project}
}

// service is a Cloud Run service as gcloud describes it.
type service struct {
	Spec struct {
		Template struct {
			Metadata struct {
				Annotations map[string]string `json:"annotations"`
			} `json:"metadata"`
		} `json:"template"`
	} `json:"spec"`
	Status struct {
		LatestReadyRevisionName   string `json:"latestReadyRevisionName"`
		LatestCreatedRevisionName string `json:"latestCreatedRevisionName"`
		Traffic                   []struct {
			RevisionName string `json:"revisionName"`
			Percent      int    `json:"percent"`
		} `json:"traffic"`
	} `json:"status"`
}

// serves reports whether the service's latest revision is ready, is not
// old, and takes all traffic.
func (s service) serves(old string) bool {
	latest := s.Status.LatestReadyRevisionName
	if latest == "" || latest == old || latest != s.Status.LatestCreatedRevisionName {
		return false
	}
	var percent int
	for _, tr := range s.Status.Traffic {
		if tr.RevisionName == latest {
			percent += tr.Percent
		}
	}
	return percent == 100
}

// FlushCoverage replaces the service's revision, since Cloud Run has no
// restart: it sets the server container's COVERAGE_GENERATION through the
// Cloud Run Admin API, waits until the new revision serves all traffic,
// deletes the old one so none of its instances lingers, and waits until
// the bucket holds a new counters file for each instance the old revision
// kept. Each of those instances writes its counters as it stops and its
// sidecar uploads them. A zero Deployment is wired: it returns nil without
// reaching the cloud.
func (p *Provider) FlushCoverage(ctx context.Context, d provider.Deployment) error {
	if d.IsZero() {
		return nil
	}
	t, err := coverageTargetOf(d)
	if err != nil {
		return err
	}
	before, err := p.coverageObjects(ctx, t)
	if err != nil {
		return err
	}
	var s service
	if err := p.gcloud(ctx, &s, append([]string{"run", "services", "describe", t.service}, t.at()...)...); err != nil {
		return err
	}
	old := s.Status.LatestReadyRevisionName
	if !revisionRef.MatchString(old) {
		return ErrCoverageRevision
	}
	instances, err := strconv.Atoi(s.Spec.Template.Metadata.Annotations[minScaleAnnotation])
	if err != nil || instances < 1 {
		instances = 1
	}
	generation := generationVariable + "=" + strconv.FormatInt(time.Now().UnixNano(), 10)
	// gcloud takes every flag after --container for the container's own, so
	// the command's own come before it.
	if _, _, err := p.cli.Run(ctx, "gcloud", append(append([]string{"run", "services", "update", t.service}, t.at()...),
		"--quiet", "--container", serverContainer, "--update-env-vars", generation)...); err != nil {
		return fmt.Errorf("gcp: %w", unavailable(err))
	}
	if err := p.settle(ctx, revisionBound, func() (bool, error) {
		var now service
		if err := p.gcloud(ctx, &now, append([]string{"run", "services", "describe", t.service}, t.at()...)...); err != nil {
			return false, err
		}
		return now.serves(old), nil
	}); err != nil {
		return fmt.Errorf("gcp: the new revision: %w", err)
	}
	if _, _, err := p.cli.Run(ctx, "gcloud", append(append([]string{"run", "revisions", "delete", old}, t.at()...), "--quiet")...); err != nil {
		return fmt.Errorf("gcp: %w", unavailable(err))
	}
	if err := p.settle(ctx, drainBound, func() (bool, error) {
		found, err := p.read(ctx, nil, revisionGone, append([]string{"run", "revisions", "describe", old}, t.at()...)...)
		return !found, err
	}); err != nil {
		return fmt.Errorf("gcp: the old revision: %w", err)
	}
	if err := p.settle(ctx, uploadBound, func() (bool, error) {
		after, err := p.coverageObjects(ctx, t)
		return counters(after) >= counters(before)+instances, err
	}); err != nil {
		return fmt.Errorf("%w: %w", ErrCoverageLost, err)
	}
	return nil
}

// counters is how many of names are counters files.
func counters(names []string) int {
	var n int
	for _, name := range names {
		if strings.HasPrefix(name[strings.LastIndex(name, "/")+1:], coverflush.CountersPrefix) {
			n++
		}
	}
	return n
}

// settle runs check every poll interval until it reports done, fails, or
// bound passes.
func (p *Provider) settle(ctx context.Context, bound time.Duration, check func() (bool, error)) error {
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	interval := p.PollInterval
	if interval <= 0 {
		interval = PollInterval
	}
	for {
		done, err := check()
		if err != nil {
			return err
		}
		if done {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: %w", provider.ErrUnavailable, ctx.Err())
		case <-time.After(interval):
		}
	}
}

// unavailable makes err ErrUnavailable unless it already is.
func unavailable(err error) error {
	if errors.Is(err, provider.ErrUnavailable) {
		return err
	}
	return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
}

// coverageObjects are the names of the bucket's objects below
// provider.CoveragePrefix.
func (p *Provider) coverageObjects(ctx context.Context, t coverageTarget) ([]string, error) {
	var listed []struct {
		Name string `json:"name"`
	}
	if _, err := p.read(ctx, &listed, noObjects, "storage", "objects", "list",
		"gs://"+t.bucket+"/"+provider.CoveragePrefix+"/**", "--project", t.project); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(listed))
	for _, o := range listed {
		names = append(names, o.Name)
	}
	return names, nil
}

// FetchCoverage downloads every object below provider.CoveragePrefix in
// the deployment's bucket, coverage/<instance host name>/<file>, to
// dir/<instance host name>/<file>, and deletes each once it is written.
// It refuses an object that is not a coverage file of one host.
func (p *Provider) FetchCoverage(ctx context.Context, d provider.Deployment, dir string) error {
	t, err := coverageTargetOf(d)
	if err != nil {
		return err
	}
	names, err := p.coverageObjects(ctx, t)
	if err != nil {
		return err
	}
	for _, key := range names {
		host, name, ok := strings.Cut(strings.TrimPrefix(key, provider.CoveragePrefix+"/"), "/")
		if !strings.HasPrefix(key, provider.CoveragePrefix+"/") || !ok || host == "" || host == "." || host == ".." ||
			strings.ContainsAny(host, `\`) || !coverflush.CoverageFile(name) {
			return ErrCoverageObject
		}
		url := "gs://" + t.bucket + "/" + key
		body, _, err := p.cli.Run(ctx, "gcloud", "storage", "cat", url, "--project", t.project)
		if err != nil {
			return fmt.Errorf("gcp: %w", unavailable(err))
		}
		if err := os.MkdirAll(filepath.Join(dir, host), 0o750); err != nil {
			return fmt.Errorf("gcp: coverage: %w", err)
		}
		if err := os.WriteFile(filepath.Join(dir, host, name), body, 0o600); err != nil {
			return fmt.Errorf("gcp: coverage: %w", err)
		}
		if _, _, err := p.cli.Run(ctx, "gcloud", "storage", "rm", url, "--project", t.project, "--quiet"); err != nil {
			return fmt.Errorf("gcp: %w", unavailable(err))
		}
	}
	return nil
}
