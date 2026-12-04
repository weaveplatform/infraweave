package hosted

import (
	"context"
	"fmt"
	"time"
)

// Provider uses a quick tunnel and a dedicated repository scope on a hosted
// provider. Terraform applies the current run's repositories separately.
type Provider struct {
	*Tunnel
	Repositories *Repositories
}

// Up removes stale lab repositories before opening a delivery path.
func (p *Provider) Up(ctx context.Context) error {
	sweep, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := p.Repositories.Sweep(sweep, time.Now()); err != nil {
		return fmt.Errorf("sweep stale VCS repositories: %w", err)
	}
	return p.Tunnel.Up(ctx)
}

// VerifyRemoved confirms Terraform removed the current run's repositories.
func (p *Provider) VerifyRemoved(ctx context.Context, names [2]string) error {
	check, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return p.Repositories.VerifyRemoved(check, names)
}
