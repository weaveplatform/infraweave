package onboard

import (
	"context"
	"fmt"
	"net/http"

	"github.com/weaveplatform/infraweave/internal/platform/labcoverage"
)

// CollectServerCoverage authenticates to the instrumented server's operator
// route using the run's installation credential, then saves its snapshot.
func CollectServerCoverage(ctx context.Context, c Config, directory string) error {
	const step = "server coverage"
	b := c.browser()
	token, err := operatorToken(ctx, b, c.Secrets)
	if err != nil {
		return fmt.Errorf("authenticate server coverage collection: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, b.origin+labcoverage.ServerPath, nil)
	if err != nil {
		return refused(step)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := b.Do(req)
	if err != nil {
		return &Refused{Step: step, Cause: cause(err)}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != labcoverage.ContentType {
		return &Refused{Step: step, Status: resp.StatusCode}
	}
	if err := labcoverage.Store(resp.Body, directory); err != nil {
		return fmt.Errorf("collect server coverage data: %w", err)
	}
	return nil
}
