package tunnel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/weaveplatform/infraweave/test/deps"
)

// Tool returns the path of the checksum-verified cloudflared for linux/arch
// and a function that releases what holds it.
type Tool func(ctx context.Context, arch string) (path string, release func(context.Context) error, err error)

// Pinned is the Tool that downloads cloudflared at its pin in test/deps.
func Pinned(ctx context.Context, arch string) (string, func(context.Context) error, error) {
	d := &deps.Dependencies{}
	path, err := d.Tool(ctx, deps.Cloudflared, arch)
	return path, d.Close, err //nolint:wrapcheck // Install names the step
}

// Install copies tool's cloudflared for goos/arch to destination, a new
// file executable by its owner alone. The pin is a Linux build, so any
// other goos is refused before anything is fetched.
func Install(ctx context.Context, tool Tool, goos, arch, destination string) (result error) {
	if goos != "linux" {
		return fmt.Errorf("%w: the pinned cloudflared runs on Linux, not %s", ErrTunnel, goos)
	}
	if destination == "" {
		return fmt.Errorf("%w: --destination is required", ErrTunnel)
	}
	path, release, err := tool(ctx, arch)
	if release != nil {
		defer func() {
			if err := release(context.WithoutCancel(ctx)); err != nil {
				result = errors.Join(result, fmt.Errorf("%w: release the pinned cloudflared: %w", ErrTunnel, err))
			}
		}()
	}
	if err != nil {
		return fmt.Errorf("%w: fetch the pinned cloudflared: %w", ErrTunnel, err)
	}
	in, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("%w: open the pinned cloudflared: %w", ErrTunnel, err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(destination, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o700)
	if err != nil {
		return fmt.Errorf("%w: create %s: %w", ErrTunnel, destination, err)
	}
	_, copyErr := io.Copy(out, in)
	if err := errors.Join(copyErr, out.Close()); err != nil {
		return fmt.Errorf("%w: write %s: %w", ErrTunnel, destination, err)
	}
	return nil
}
