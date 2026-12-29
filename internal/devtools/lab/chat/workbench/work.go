package workbench

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/moby/moby/client"

	"github.com/weaveplatform/infraweave/internal/agent/executor/docker"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/runnerimages"
	"github.com/weaveplatform/infraweave/test/deps"
)

// work makes a worker pool and starts a launcher of it on this machine,
// whose runs are containers of the same Docker.
func (b *Bench) work(ctx context.Context) error {
	pull, err := b.docker.ImagePull(ctx, runnerimages.Terraform, client.ImagePullOptions{})
	if err == nil {
		err = pull.Wait(ctx)
	}
	if err != nil {
		return fmt.Errorf("pull the runner's image: %w", err)
	}
	request, keyFile, err := b.poolKey()
	if err != nil {
		return err
	}
	var pool struct {
		ID     string `json:"id"`
		Config string `json:"config"`
	}
	if err := b.Call(ctx, http.MethodPost, "/worker-pools", map[string]string{"name": Stack, "space": Space, "certificateSigningRequest": request}, &pool); err != nil {
		return err
	}
	b.pool = pool.ID
	token, err := local(pool.Config, "http://127.0.0.1:"+b.serverPort)
	if err != nil {
		return err
	}
	cache := filepath.Join(b.Directory, "launcher")
	if err := os.Mkdir(cache, 0o700); err != nil {
		return fmt.Errorf("the launcher's cache: %w", err)
	}
	b.undo(func(ctx context.Context) error { return b.discardRuns(ctx, cache) })
	return b.start(ctx, "launcher", map[string]any{"launcher": map[string]any{
		"token": token, "private_key": keyFile, "poll_timeout": "5s", "cache_dir": cache,
		"admin_listen": "127.0.0.1:" + b.launcherPort, "default_runner_image": runnerimages.Terraform,
		"docker": map[string]any{"network": b.network, "runner_binary": b.linux},
	}}, b.launcherPort, "/startupz", "DOCKER_HOST="+b.docker.DaemonHost())
}

// discardRuns removes the containers of the launcher's runs. A launcher that
// stops leaves them, because it could start again and go on.
func (b *Bench) discardRuns(ctx context.Context, cache string) error {
	var state struct {
		Worker string `json:"worker"`
	}
	raw, err := os.ReadFile(filepath.Join(cache, "worker.json")) //nolint:gosec // a file of the private directory
	if err != nil || json.Unmarshal(raw, &state) != nil || state.Worker == "" {
		// It never registered, so it was given no run.
		return nil //nolint:nilerr // see above
	}
	for _, label := range []string{docker.LabelWorker, docker.LabelCommandWorker} {
		if err := discard(ctx, b.docker, "label", label+"="+state.Worker); err != nil {
			return fmt.Errorf("remove the runs' containers: %w", err)
		}
	}
	return nil
}

// poolKey makes the pool's key, and answers the request for its certificate
// and the file the key is in.
func (b *Bench) poolKey() (request, file string, err error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", fmt.Errorf("the pool's key: %w", err)
	}
	private, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return "", "", fmt.Errorf("the pool's key: %w", err)
	}
	der, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: Stack}}, key)
	if err != nil {
		return "", "", fmt.Errorf("the pool's certificate request: %w", err)
	}
	file = filepath.Join(b.Directory, "pool.key")
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: private}), 0o600); err != nil {
		return "", "", fmt.Errorf("the pool's key: %w", err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE REQUEST", Bytes: der})), file, nil
}

// local is a pool token that names endpoint as its server, so that the
// launcher does not go through the public address, which refuses it.
func local(token, endpoint string) (string, error) {
	fields := map[string]any{}
	raw, err := base64.StdEncoding.DecodeString(token)
	if err == nil {
		err = json.Unmarshal(raw, &fields)
	}
	if err != nil {
		return "", fmt.Errorf("the pool's token: %w", err)
	}
	fields["endpoint"] = endpoint
	raw, err = json.Marshal(fields)
	if err != nil {
		return "", fmt.Errorf("the pool's token: %w", err)
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}

// stack makes the stack once infraweave knows the Terraform releases, and
// waits until it follows its commit.
func (b *Bench) stack(ctx context.Context) error {
	if err := deps.Eventually(ctx, "the list of Terraform releases", func(ctx context.Context) (bool, error) {
		var versions struct {
			Items []json.RawMessage `json:"items"`
		}
		err := b.Call(ctx, http.MethodGet, "/terraform-versions", nil, &versions)
		return len(versions.Items) > 0, err
	}); err != nil {
		return err //nolint:wrapcheck // names what it waited for
	}
	provider, pool, address := api.VCSProvider("GIT"), b.pool, b.git.CloneURL(Stack)
	in := api.StackCreateRequest{ManageState: true, Input: api.StackInput{
		Name: Stack, Repository: Stack, Branch: "main", Provider: &provider, RepositoryURL: &address, Space: new(Space), WorkerPool: &pool,
	}}
	if err := b.Call(ctx, http.MethodPost, "/stacks", in, nil); err != nil {
		return err
	}
	//nolint:wrapcheck // names what it waited for
	return deps.Eventually(ctx, "the stack to follow its commit", func(ctx context.Context) (bool, error) {
		var s api.Stack
		err := b.Call(ctx, http.MethodGet, "/stacks/"+Stack, nil, &s)
		return s.TrackedCommit != nil && s.TrackedCommit.Hash == b.commit, err
	})
}
