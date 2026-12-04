package gitlab

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/pki"
)

const (
	readyTimeout = 15 * time.Minute
	readyPoll    = 5 * time.Second
)

func (s *Service) waitReady(ctx context.Context) error {
	ca, err := os.ReadFile(filepath.Join(s.directory, pki.CA)) //nolint:gosec // the run owns the TLS fixture
	if err != nil {
		return fmt.Errorf("%w: read readiness CA: %w", ErrGitLab, err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(ca) {
		return fmt.Errorf("%w: readiness CA holds no certificate", ErrGitLab)
	}
	client := &http.Client{
		Timeout:       3 * time.Second,
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	defer client.CloseIdleConnections()
	bounded, cancel := context.WithTimeout(ctx, readyTimeout)
	defer cancel()
	return waitForSignIn(bounded, client, s.origin+"/users/sign_in", readyPoll)
}

func waitForSignIn(ctx context.Context, client *http.Client, endpoint string, interval time.Duration) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return fmt.Errorf("%w: build readiness request: %w", ErrGitLab, err)
		}
		resp, err := client.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("%w: sign-in page did not become ready: %w", ErrGitLab, context.Cause(ctx))
		case <-ticker.C:
		}
	}
}
