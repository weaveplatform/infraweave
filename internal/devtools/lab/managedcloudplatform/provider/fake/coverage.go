package fake

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// CoverageHost is the host name of the fake hosting deployment's one
// server instance, which its coverage objects are written below.
const CoverageHost = "fake-server-1"

// coverageFixture is what that instance writes as it exits: the meta and
// counters files of testdata/coverage/program, built with -cover
// -covermode=atomic and run once, so go tool covdata reads them as it
// reads a server's.
//
//go:embed testdata/coverage/server
var coverageFixture embed.FS

// ErrNoDeployment is returned by FlushCoverage for a deployment whose
// platform the fake cloud does not hold.
var ErrNoDeployment = errors.New("the fake cloud holds no platform of the deployment's owner")

// CoverageFixture returns the two files the fake server instance writes,
// by name.
func CoverageFixture() map[string][]byte {
	out := map[string][]byte{}
	entries, _ := fs.ReadDir(coverageFixture, "testdata/coverage/server")
	for _, e := range entries {
		raw, _ := fs.ReadFile(coverageFixture, "testdata/coverage/server/"+e.Name())
		out[e.Name()] = raw
	}
	return out
}

// OnRestart has each later FlushCoverage call do, for what the replaced
// server instances leave, such as a line in the server's log.
func (p *Provider) OnRestart(do func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.restarted = do
}

// FlushCoverage writes the fixture to the deployment's object store under
// coverage/<CoverageHost>/, as its server instance does when it exits,
// and returns; the zero Deployment is wired. It fails for a deployment
// whose platform record is gone. OnRestart's function runs once the files are
// written, as the instance that replaces the one that exited starts.
func (p *Provider) FlushCoverage(_ context.Context, d provider.Deployment) error {
	if d.IsZero() {
		return nil
	}
	if err := p.fault("FlushCoverage"); err != nil {
		return err
	}
	_, ok, err := p.cloud.Get(KindPlatform, "platform/"+d.Owner)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	case !ok:
		return ErrNoDeployment
	}
	p.mu.Lock()
	restarted := p.restarted
	p.mu.Unlock()
	if restarted != nil {
		defer restarted()
	}
	for name, raw := range CoverageFixture() {
		if err := p.cloud.PutObject(d.Owner, path.Join(provider.CoveragePrefix, CoverageHost, name), raw); err != nil {
			return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
		}
	}
	return nil
}

// FetchCoverage moves every object below the deployment's coverage/ into
// dir, at its key below that prefix.
func (p *Provider) FetchCoverage(_ context.Context, d provider.Deployment, dir string) error {
	if err := p.fault("FetchCoverage"); err != nil {
		return err
	}
	keys, err := p.cloud.Objects(d.Owner, provider.CoveragePrefix)
	if err != nil {
		return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	}
	for _, key := range keys {
		raw, err := p.cloud.Object(d.Owner, key)
		if err != nil {
			return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
		}
		file := filepath.Join(dir, filepath.FromSlash(strings.TrimPrefix(key, provider.CoveragePrefix+"/")))
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return fmt.Errorf("fetch coverage: %w", err)
		}
		if err := os.WriteFile(file, raw, 0o600); err != nil {
			return fmt.Errorf("fetch coverage: %w", err)
		}
		if err := p.cloud.DeleteObject(d.Owner, key); err != nil {
			return fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
		}
	}
	return nil
}
