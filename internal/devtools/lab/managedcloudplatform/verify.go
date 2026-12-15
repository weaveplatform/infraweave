package managedcloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/localdockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// The controls Verify checks, in order.
const (
	ControlManifest = "manifest"
	ControlClusters = "clusters"
	ControlPlatform = "platform"
)

// ReadyBound bounds the wait for the deployment and Dex to answer when a
// run is verified: the deployment was ready when it was brought up, so a
// verify that waits longer is looking at a deployment that went away.
const ReadyBound = 60 * time.Second

// ErrControl is returned by Verify for the first control that fails.
var ErrControl = errors.New("control failed")

// Verify checks the deployment in r.Directory without provisioning or
// destroying anything, stopping at the first control that fails: the
// manifest acceptance.json is the journal's (verifyManifest), the cloud
// reports every worker pool cloud's cluster ready, and the deployment and
// Dex answer their discovery documents within ReadyBound. It writes
// verify.json.
func (p *Platform) Verify(ctx context.Context, r testinfrastructure.Run) (localdockerservices.Verification, error) {
	j, err := journal.Read(r.Directory)
	if err != nil {
		return localdockerservices.Verification{}, fmt.Errorf("verify: %w", err)
	}
	if j.Kind != journal.KindManagedCloudPlatform {
		return localdockerservices.Verification{}, fmt.Errorf("verify: %w: the journal names owner %s of kind %q", ErrControl, j.Owner, j.Kind)
	}
	v := localdockerservices.Verification{Owner: j.Owner}
	var m *deployment.Manifest
	controls := []struct {
		name  string
		check func() error
	}{
		{ControlManifest, func() error {
			var err error
			if m, err = deployment.Read(filepath.Join(r.Directory, acceptancerun.ManifestFile)); err != nil {
				return err //nolint:wrapcheck // the manifest package names the file
			}
			return verifyManifest(*m, *j)
		}},
		{ControlClusters, func() error { return p.clustersReady(ctx, *j) }},
		{ControlPlatform, func() error { return p.platformReady(ctx, *j, *m) }},
	}
	var failed error
	for _, c := range controls {
		if err := c.check(); err != nil {
			v.Controls = append(v.Controls, localdockerservices.Control{Name: c.name, Error: err.Error()})
			failed = fmt.Errorf("%w: %s: %w", ErrControl, c.name, err)
			break
		}
		v.Controls = append(v.Controls, localdockerservices.Control{Name: c.name, Passed: true})
	}
	v.Passed = failed == nil
	if err := journal.WriteJSON(filepath.Join(r.Directory, localdockerservices.VerifyFile), v); err != nil {
		return v, errors.Join(failed, fmt.Errorf("verify record: %w", err))
	}
	return v, failed
}

// clustersReady reads back each journalled cluster through its cloud's
// provider and requires it ready.
func (p *Platform) clustersReady(ctx context.Context, j journal.Deployment) error {
	var problems []error
	for _, cloud := range slices.Sorted(maps.Keys(j.Clouds)) {
		pr, err := p.providers().Lookup(cloud)
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", cloud, err))
			continue
		}
		var cluster clusterRecord
		if err := json.Unmarshal(j.Clouds[cloud].Cluster, &cluster); err != nil || cluster.Name == "" {
			problems = append(problems, fmt.Errorf("%w: %s: the journal records no cluster", ErrControl, cloud))
			continue
		}
		state, err := pr.Cluster(ctx, provider.Identifiers(j.Clouds[cloud].Identifiers), cluster.Name)
		switch {
		case err != nil:
			problems = append(problems, fmt.Errorf("%s: %w", cloud, err))
		case state != provider.ClusterReady:
			problems = append(problems, fmt.Errorf("%w: %s: the cluster is %s", ErrControl, cloud, state))
		}
	}
	return errors.Join(problems...)
}

// platformReady waits up to ReadyBound for the manifest's platform and
// the journalled Dex to answer.
func (p *Platform) platformReady(ctx context.Context, j journal.Deployment, m deployment.Manifest) error {
	c := onboard.Config{Platform: onboard.Platform{PublicURL: m.Platform.PublicURL, Issuer: j.Issuer}}
	return p.onboarder().WaitReady(ctx, c, time.Now().Add(ReadyBound)) //nolint:wrapcheck // the control names the step
}
