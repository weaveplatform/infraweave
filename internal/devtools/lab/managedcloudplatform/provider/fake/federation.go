package fake

import (
	"context"
	"slices"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// ServerPrincipal is provider.ServerPrincipalOf.
func (p *Provider) ServerPrincipal(_ context.Context, d provider.Deployment, targetCloud string) (provider.TrustedPrincipal, error) {
	if err := p.fault("ServerPrincipal"); err != nil {
		return provider.TrustedPrincipal{}, err
	}
	return provider.ServerPrincipalOf(d, targetCloud) //nolint:wrapcheck // the helper names the missing value
}

// WorkerPrincipal is provider.WorkerPrincipalOf.
func (p *Provider) WorkerPrincipal(_ context.Context, w deployment.WorkerHosting, target provider.Target) (provider.TrustedPrincipal, error) {
	if err := p.fault("WorkerPrincipal"); err != nil {
		return provider.TrustedPrincipal{}, err
	}
	return provider.WorkerPrincipalOf(w, target) //nolint:wrapcheck // the helper names the missing value
}

// Audit adds records AuditRecords answers, as a cloud's audit log that
// has delivered them.
func (p *Provider) Audit(records ...provider.AuditRecord) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.audit = append(p.audit, records...)
}

// NoAuditSource makes AuditRecords return provider.ErrNoAuditSource, as a
// cloud that keeps no audit record of a relying party's use.
func (p *Provider) NoAuditSource() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.noAudit = true
}

// AuditRecords are the records Audit added of any of runs at or after
// since, in the order added.
func (p *Provider) AuditRecords(_ context.Context, _ provider.Identifiers, since time.Time, runs []string) ([]provider.AuditRecord, error) {
	if err := p.fault("AuditRecords"); err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.noAudit {
		return nil, provider.ErrNoAuditSource
	}
	var out []provider.AuditRecord
	for _, r := range p.audit {
		if slices.Contains(runs, r.Run) && !r.Time.Before(since) {
			out = append(out, r)
		}
	}
	return out, nil
}

// RelyingPartyVariable is the variable the credential federation fixture
// root reads the cloud it records its relying parties in from.
const RelyingPartyVariable = "target_cloud"

// RelyingPartyVariables name the provider's ID as the fixture root's
// target_cloud, the fake cloud directory its record goes to; a fake
// cloud's identifiers name nothing else the root reads.
func (p *Provider) RelyingPartyVariables(provider.Identifiers) (map[string]any, error) {
	if err := p.fault("RelyingPartyVariables"); err != nil {
		return nil, err
	}
	return map[string]any{RelyingPartyVariable: p.ID()}, nil
}
