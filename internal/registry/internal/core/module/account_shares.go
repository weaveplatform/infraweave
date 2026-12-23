package module

import (
	"context"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// AccountShares writes the account side of a module's shares in the
// module's write transaction and leaves its spaces alone; pointer locates
// subdomains in the request. The sharing service implements it.
type AccountShares interface {
	ShareAccounts(ctx context.Context, p kernel.Principal, m port.Module, subdomains []string, pointer string) error
}

// BindAccountShares makes a the writer of a module's account shares.
func (s *Service) BindAccountShares(a AccountShares) { s.accountShares = a }

// shareAccounts makes the accounts subdomains name the account side of
// m's shares; nil subdomains keep them.
func (s *Service) shareAccounts(ctx context.Context, p kernel.Principal, m port.Module, subdomains *[]string, pointer string) error {
	if subdomains == nil || s.accountShares == nil {
		return nil
	}
	return s.accountShares.ShareAccounts(ctx, p, m, *subdomains, pointer) //nolint:wrapcheck // the sharing service names its refusals
}
