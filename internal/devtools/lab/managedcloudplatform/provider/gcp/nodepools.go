package gcp

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// ErrUnstable is returned by a drain whose context ends while some node
// pool instance groups are still not stable; the error names each one.
var ErrUnstable = errors.New("the node pool instance groups are not stable")

// drainPermissions are what a drain needs beyond reading its cluster: the
// managed instance groups' readback and resize, and the zonal operation a
// resize waits on.
var drainPermissions = []string{
	"compute.instanceGroupManagers.get", "compute.instanceGroupManagers.update", "compute.zoneOperations.get",
}

// The provider drains node pools before a worker cluster's destroy.
var _ provider.NodePoolDrainer = (*Provider)(nil)

// gkeCluster is a GKE cluster as gcloud answers it: the instance groups of
// each of its node pools, one a zone.
type gkeCluster struct {
	NodePools []struct {
		InstanceGroupURLs []string `json:"instanceGroupUrls"`
	} `json:"nodePools"`
}

// instanceGroup is one zonal managed instance group of a node pool.
type instanceGroup struct{ zone, name string }

// String is the group's zone and name, which name it without its project.
func (g instanceGroup) String() string { return g.zone + "/" + g.name }

// groupPath is the end of an instance group URL: its project, zone and
// name.
var groupPath = regexp.MustCompile(`/projects/([^/]+)/zones/([^/]+)/instanceGroupManagers/([^/]+)$`)

// groupsOf are c's instance groups, each refused unless its URL names a
// group of project in a well-formed zone, so no command reaches another
// project or reads a URL's part as a flag.
func groupsOf(project string, c gkeCluster) ([]instanceGroup, error) {
	var out []instanceGroup
	for _, pool := range c.NodePools {
		for _, url := range pool.InstanceGroupURLs {
			m := groupPath.FindStringSubmatch(url)
			if m == nil || m[1] != project || !zone.MatchString(m[2]) || !name.MatchString(m[3]) {
				return nil, fmt.Errorf("%w: a node pool instance group URL is malformed or names another project", ErrMalformed)
			}
			out = append(out, instanceGroup{zone: m[2], name: m[3]})
		}
	}
	return out, nil
}

// DrainNodePools scales the instance groups of every node pool of the GKE
// clusters labelled with owner to 0 and returns once each is stable at 0
// or gone. A group whose zone cannot supply its machines stays unstable
// while its target size is above 0, and GKE's node pool delete then fails
// or waits on it; at 0 the group settles and the delete takes seconds. An
// existing cluster a run borrows carries no owner label and is never
// listed.
func (p *Provider) DrainNodePools(ctx context.Context, ids provider.Identifiers, owner string) error {
	if err := check(ids); err != nil {
		return err
	}
	if !ownerShape.MatchString(owner) {
		return fmt.Errorf("%w: the owner", ErrMalformed)
	}
	project := ids[ProjectIDKey]
	var clusters []gkeCluster
	if err := p.gcloud(ctx, &clusters, "container", "clusters", "list", "--project", project,
		"--filter", "resourceLabels."+journal.GCPOwnerLabel+"="+owner); err != nil {
		return err
	}
	var groups []instanceGroup
	for _, c := range clusters {
		g, err := groupsOf(project, c)
		if err != nil {
			return err
		}
		groups = append(groups, g...)
	}
	return p.drain(ctx, project, groups)
}

// drainCluster drains the node pools of the cluster t names; a cluster
// already gone has none.
func (p *Provider) drainCluster(ctx context.Context, t target) error {
	var c gkeCluster
	found, err := p.read(ctx, &c, presentMarkers, "container", "clusters", "describe", t.name,
		"--location", t.location, "--project", t.project)
	switch {
	case err != nil:
		return fmt.Errorf("gcp: the cluster's node pools: %w", err)
	case !found:
		return nil
	}
	groups, err := groupsOf(t.project, c)
	if err != nil {
		return err
	}
	return p.drain(ctx, t.project, groups)
}

// drain reads each group back one poll interval apart, resizes one whose
// target size is not 0, which also undoes an autoscaler's scale-up since
// the last read, and returns once every group is stable at 0 or gone, or
// fails with ErrUnstable naming the groups that are not when ctx ends.
func (p *Provider) drain(ctx context.Context, project string, pending []instanceGroup) error {
	for {
		var next []instanceGroup
		for i, g := range pending {
			var mig struct {
				TargetSize int `json:"targetSize"`
				Status     struct {
					IsStable bool `json:"isStable"`
				} `json:"status"`
			}
			found, err := p.read(ctx, &mig, presentMarkers, "compute", "instance-groups", "managed", "describe", g.name,
				"--zone", g.zone, "--project", project)
			if err == nil && found && mig.TargetSize != 0 {
				_, err = p.read(ctx, nil, presentMarkers, "compute", "instance-groups", "managed", "resize", g.name,
					"--size", "0", "--zone", g.zone, "--project", project)
			}
			switch {
			case err != nil && ctx.Err() != nil:
				return unstable(append(next, pending[i:]...), ctx.Err())
			case err != nil:
				return fmt.Errorf("gcp: instance group %s: %w", g, err)
			case found && (mig.TargetSize != 0 || !mig.Status.IsStable):
				next = append(next, g)
			}
		}
		pending = next
		if len(pending) == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return unstable(pending, ctx.Err())
		case <-time.After(p.interval()):
		}
	}
}

// unstable is ErrUnstable naming groups, for the reason ctx ended.
func unstable(groups []instanceGroup, cause error) error {
	names := make([]string, len(groups))
	for i, g := range groups {
		names[i] = g.String()
	}
	return fmt.Errorf("%w: %s: %w", ErrUnstable, strings.Join(names, ", "), cause)
}

// interval is the wait between two readbacks: PollInterval, or the
// package's when it names none.
func (p *Provider) interval() time.Duration {
	if p.PollInterval > 0 {
		return p.PollInterval
	}
	return PollInterval
}
