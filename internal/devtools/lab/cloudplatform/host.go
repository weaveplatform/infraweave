package cloudplatform

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/cloudplatform/runstate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/onboard"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/platform"
)

var serverImage = regexp.MustCompile(`^ghcr\.io/weaveplatform/infraweave@sha256:[0-9a-f]{64}$`)

// WorkerHost keeps the runner's Dex and API credentials available through
// teardown. Manifest includes the platform attachment after onboarding.
type WorkerHost struct {
	*RunnerDex
	cloud  string
	owner  string
	config onboard.Config
	tenant onboard.Evidence
}

// StartHost creates the runner-side issuer, provisions the cloud platform
// with the release's verified image, and onboards the run's tenants. After
// the issuer starts, the caller must run worker teardown with Offboard and
// then close the returned host even when provisioning fails.
func (w WorkerStages) StartHost(ctx context.Context, r platform.Run, local *dockerservices.Platform, cloudflared string, release Release, in Inputs) (*WorkerHost, error) {
	j, _, err := w.State.LoadJournal(ctx)
	if err != nil {
		return nil, fmt.Errorf("read the host stage's journal: %w", err)
	}
	if j.Owner != r.Owner || j.Suite != r.Suite.Name || j.Revision != w.Revision ||
		j.Clouds[j.Platform] == nil || j.Clouds[j.Platform].Stages[string(Host)] != "pending" ||
		r.Suite.Bounds == nil || !maps.Equal(in.Identifiers, j.Clouds[j.Platform].Identifiers) {
		return nil, fmt.Errorf("%w: hosting needs the run's pending platform stage and preflight inputs", ErrStage)
	}
	if release.moduleRevision != w.Revision || !serverImage.MatchString(release.image) {
		return nil, fmt.Errorf("%w: hosting requires the verified infraweave server image digest", ErrStage)
	}
	secrets, err := onboard.NewFixtureSecrets()
	if err != nil {
		return nil, fmt.Errorf("create host credentials: %w", err)
	}
	if w.Redactor == nil {
		w.Redactor = j.Redactor()
	}
	for _, value := range []string{secrets.OperatorSecret, secrets.BreakGlassPassword, secrets.BreakGlassHash} {
		w.Redactor.Secret(value, "[redacted lab credential]")
	}
	dex, err := openRunnerDex(ctx, local, r, cloudflared)
	if err != nil {
		return nil, err
	}
	host := &WorkerHost{
		RunnerDex: dex, cloud: j.Platform, owner: j.Owner,
		config: onboard.Config{
			Platform: onboard.Platform{Issuer: dex.Issuer},
			Secrets:  secrets,
		},
	}
	if r.Progress != nil {
		host.config.Progress = func(step string) { r.Progress.Line(j.Platform, step) }
	}
	return host, w.provisionHost(ctx, r, host, release.image, in.Platform)
}

func (w WorkerStages) provisionHost(ctx context.Context, r platform.Run, host *WorkerHost, image string, vars Variables) error {
	vars = maps.Clone(vars)
	if vars == nil {
		vars = make(Variables)
	}
	// Existing private inputs can still contain the settings for custom DNS.
	for _, key := range []string{"domain_name", "route53_zone_id", "dns_zone", "dns_managed_zone", "ingress_cidrs"} {
		delete(vars, key)
	}
	credential := runstate.HostCredential{ID: host.config.Secrets.OperatorID, Secret: host.config.Secrets.OperatorSecret}
	root, err := w.State.Root(host.cloud, string(Host))
	if err != nil {
		return fmt.Errorf("select platform recovery state: %w", err)
	}
	if err := root.PutHostCredential(ctx, credential); err != nil {
		return fmt.Errorf("checkpoint the platform recovery credential: %w", err)
	}
	digest := sha256.Sum256([]byte(credential.Secret))
	keys := []map[string]string{{
		"id": host.config.Secrets.OperatorID, "secret_sha256": hex.EncodeToString(digest[:]),
	}}
	for name, value := range map[string]any{"operator_keys": keys, "image": image, "oidc_issuer": host.Issuer} {
		raw, err := json.Marshal(value)
		if err != nil {
			return fmt.Errorf("encode a platform stage input: %w", err)
		}
		vars[name] = raw
	}
	bounds := r.Suite.Bounds
	raw, err := w.Apply(ctx, host.cloud, Host, vars, time.Duration(bounds.ProvisionSeconds)*time.Second)
	if err != nil {
		return err
	}
	var out rootOutput
	if json.Unmarshal(raw, &out) != nil || !httpsOrigin(out.PublicURL) || out.IDP.Issuer != host.Issuer {
		return fmt.Errorf("%w: the platform output needs a public HTTPS origin and the run's issuer", ErrStage)
	}
	host.config.Platform.PublicURL = out.PublicURL
	ready, cancel := context.WithTimeout(ctx, time.Duration(bounds.ReadinessSeconds)*time.Second)
	defer cancel()
	if err := host.startServices(ready, dockerservices.DexFixture{
		PlatformOrigin: out.PublicURL, Secrets: host.config.Secrets, Redactor: w.Redactor,
	}); err != nil {
		return err
	}
	host.Manifest.DeployedOn = r.Platform
	deadline, _ := ready.Deadline()
	if err := onboard.WaitReady(ready, host.config, deadline); err != nil {
		return fmt.Errorf("wait for the cloud platform and the public Dex issuer: %w", err)
	}
	keysDir := filepath.Join(r.Directory, "keys")
	if err := os.Mkdir(keysDir, 0o700); err != nil {
		return fmt.Errorf("create the private platform keys directory: %w", err)
	}
	record, err := onboard.Onboard(ctx, host.config, r.Owner, keysDir, func(record onboard.Record) error {
		raw, err := json.Marshal(record)
		if err != nil {
			return fmt.Errorf("encode tenant onboarding: %w", err)
		}
		return w.State.UpdateCloud(ctx, host.cloud, func(entry *journal.Cloud) error {
			if entry.Stages[string(Host)] != "applied" {
				return fmt.Errorf("%w: host is no longer applied", ErrStage)
			}
			entry.Onboarding = raw
			return nil
		})
	})
	if err != nil {
		return fmt.Errorf("onboard the cloud platform: %w", err)
	}
	section := record.PlatformSection(host.cloud, out.PublicURL, keysDir)
	section.CAFile = host.Manifest.Services.Gitea.CAFile
	host.tenant = record.Evidence()
	host.Manifest.Platform = &section
	return nil
}

// Offboard removes the run's tenants through the public API and verifies
// their absence while the original issuer is still available.
func (h *WorkerHost) Offboard(ctx context.Context, cloud string, entry *journal.Cloud) error {
	var host platformRecord
	if entry == nil || cloud != h.cloud || json.Unmarshal(entry.Platform, &host) != nil ||
		host.PublicURL != h.config.Platform.PublicURL || host.Issuer != h.Issuer {
		return fmt.Errorf("%w: tenant cleanup requires the recorded host and issuer", ErrStage)
	}
	var record onboard.Record
	if json.Unmarshal(entry.Onboarding, &record) != nil || len(record.Organizations) == 0 ||
		len(record.Organizations) > 2 || record.Organizations[0].Slug != onboard.OrganizationSlug(h.owner) ||
		len(record.Organizations) == 2 && record.Organizations[1].Slug != onboard.OtherOrganizationSlug(h.owner) {
		return fmt.Errorf("%w: tenant cleanup requires the run's organization records", ErrStage)
	}
	if _, err := onboard.Offboard(ctx, h.config, record); err != nil {
		return fmt.Errorf("remove cloud tenants: %w", err)
	}
	return nil
}

// recoverOffboard removes the run's tenants using its checkpointed operator
// credential when no in-process host is available.
func (w WorkerStages) recoverOffboard(ctx context.Context, j *journal.Deployment, entry *journal.Cloud) error {
	var host platformRecord
	var record onboard.Record
	if json.Unmarshal(entry.Platform, &host) != nil || !httpsOrigin(host.PublicURL) ||
		json.Unmarshal(entry.Onboarding, &record) != nil {
		return fmt.Errorf("%w: tenant recovery requires the recorded public host and organizations", ErrStage)
	}
	root, err := w.State.Root(j.Platform, string(Host))
	if err != nil {
		return fmt.Errorf("select platform recovery state: %w", err)
	}
	credential, err := root.LoadHostCredential(ctx)
	if err != nil {
		return fmt.Errorf("restore the platform recovery credential: %w", err)
	}
	config := onboard.Config{
		Platform: onboard.Platform{PublicURL: host.PublicURL},
		Secrets:  onboard.Secrets{OperatorID: credential.ID, OperatorSecret: credential.Secret},
	}
	if _, err := onboard.RecoverOffboard(ctx, config, j.Owner, record); err != nil {
		return fmt.Errorf("recover cloud tenant teardown: %w", err)
	}
	return nil
}
