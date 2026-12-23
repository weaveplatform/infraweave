package fake

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// ServerLogKey is the key below a deployment's object store that holds
// what its server processes logged, one entry a line.
const ServerLogKey = "server/log"

// ServerLog returns the object ServerLogKey of the deployment's store,
// empty when its servers logged nothing. It fails for a deployment whose
// platform record is gone.
func (p *Provider) ServerLog(_ context.Context, d provider.Deployment, _ time.Time) (io.ReadCloser, error) {
	if err := p.fault("ServerLog"); err != nil {
		return nil, err
	}
	_, ok, err := p.cloud.Get(KindPlatform, "platform/"+d.Owner)
	switch {
	case err != nil:
		return nil, fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	case !ok:
		return nil, ErrNoDeployment
	}
	raw, err := p.cloud.Object(d.Owner, ServerLogKey)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %w", provider.ErrUnavailable, err)
	}
	return io.NopCloser(bytes.NewReader(raw)), nil
}
