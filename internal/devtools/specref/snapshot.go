package specref

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"time"

	"gopkg.in/yaml.v3"

	refgen "github.com/weaveplatform/infraweave/test/specref"
)

// filePerm is owner-only: git records content and the executable bit, not
// the mode, so nothing is lost by keeping generated files private locally.
const filePerm = 0o600

// ErrBadCommit is returned for a Bruno ref that is not a full commit SHA.
var ErrBadCommit = errors.New("bruno ref must be a full 40-character commit SHA")

func writeFiles(dir string, files map[string][]byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("open %s: %w", dir, err)
	}
	defer root.Close()
	for _, name := range sortedKeys(files) {
		if err := root.WriteFile(name, files[name], filePerm); err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}
	}
	return nil
}

// FetchOptions say where upstream lives and which versions to pin.
type FetchOptions struct {
	Dir             string
	Endpoint        string
	Codeload        string // base URL serving <repo>/tar.gz/<ref>
	BrunoRepo       string
	BrunoRef        string
	ProviderRepo    string
	ProviderVersion string
	Terraform       string
	Fetcher         *Fetcher
	Run             CommandRunner
	Now             func() time.Time
}

var commitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Fetch refreshes every snapshot and the lock from upstream. It writes
// nothing unless every source was fetched and parsed, so a failed refresh
// never leaves a half-updated directory.
func Fetch(ctx context.Context, o FetchOptions) error {
	if !commitSHA.MatchString(o.BrunoRef) {
		return fmt.Errorf("%w: %q", ErrBadCommit, o.BrunoRef)
	}
	raw, err := o.Fetcher.Introspect(ctx, o.Endpoint)
	if err != nil {
		return err
	}
	schema, err := refgen.ParseIntrospection(raw)
	if err != nil {
		return fmt.Errorf("fetch introspection: %w", err)
	}
	schema.Normalize()
	intro, err := refgen.MarshalIntrospection(schema)
	if err != nil {
		return fmt.Errorf("fetch introspection: %w", err)
	}

	brunoTGZ, err := o.Fetcher.Get(
		ctx,
		fmt.Sprintf("%s/%s/tar.gz/%s", o.Codeload, o.BrunoRepo, o.BrunoRef),
	)
	if err != nil {
		return err
	}
	inv, err := ReadBrunoTarball(brunoTGZ)
	if err != nil {
		return err
	}

	providerTGZ, err := o.Fetcher.Get(
		ctx,
		fmt.Sprintf("%s/%s/tar.gz/refs/tags/v%s", o.Codeload, o.ProviderRepo, o.ProviderVersion),
	)
	if err != nil {
		return err
	}
	ops, err := ReadProviderTarball(providerTGZ)
	if err != nil {
		return err
	}
	ops.RetainRootFields(schema)

	tfRaw, err := FetchTerraformSchema(ctx, o.Run, o.Terraform, o.ProviderVersion)
	if err != nil {
		return err
	}
	tf, err := ParseTerraformSchema(tfRaw)
	if err != nil {
		return err
	}

	lock := refgen.Lock{
		Introspection: refgen.LockIntrospection{
			Endpoint:  o.Endpoint,
			SHA256:    digest(intro),
			FetchedAt: o.Now().UTC().Format(time.RFC3339),
		},
		Bruno: refgen.LockRepo{Repository: o.BrunoRepo, Ref: o.BrunoRef, SHA256: digest(brunoTGZ)},
		Provider: refgen.LockRepo{
			Repository: o.ProviderRepo,
			Ref:        "v" + o.ProviderVersion,
			SHA256:     digest(providerTGZ),
		},
	}
	files := map[string][]byte{refgen.FileIntrospection: intro}
	for name, v := range map[string]any{refgen.FileBruno: inv, refgen.FileTerraformOps: ops, refgen.FileTerraformSchema: tf} {
		if files[name], err = marshalJSON(v); err != nil {
			return err
		}
	}
	var lockBuf bytes.Buffer
	lockBuf.WriteString(
		"# Written by `specref fetch`; pins every upstream input of this directory.\n",
	)
	enc := yaml.NewEncoder(&lockBuf)
	enc.SetIndent(2)
	if err := enc.Encode(lock); err != nil {
		return fmt.Errorf("encode lock: %w", err)
	}
	files[refgen.FileLock] = lockBuf.Bytes()
	return writeFiles(o.Dir, files)
}

func marshalJSON(v any) ([]byte, error) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode json: %w", err)
	}
	return append(b, '\n'), nil
}

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
