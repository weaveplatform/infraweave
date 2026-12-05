package runstate

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/terraform"
	"github.com/weaveplatform/infraweave/test/lab/suite"
)

const lockSuffix = ".tflock"

var lockID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// LockRef selects one Terraform lock in a journaled run. Its zero value
// leaves locks untouched.
type LockRef struct{ cloud, root, id string }

// ParseLockRef parses the cloud/root=lock-id reported by a stopped cleanup.
func ParseLockRef(raw string) (LockRef, error) {
	if raw == "" {
		return LockRef{}, nil
	}
	path, id, _ := strings.Cut(raw, "=")
	cloud, root, _ := strings.Cut(path, "/")
	if !slices.Contains(suite.Clouds, cloud) || !rootName.MatchString(root) || !lockID.MatchString(id) {
		return LockRef{}, fmt.Errorf("%w: --unlock requires cloud/root=Terraform-lock-ID", ErrSettings)
	}
	return LockRef{cloud: cloud, root: root, id: id}, nil
}

// ReleaseLock conditionally removes the specified lock from a recorded
// root. The caller has confirmed that the process that took it has stopped.
// Cleanup still has to destroy the resources and verify provider readback.
func (r Run) ReleaseLock(ctx context.Context, revision string, ref LockRef) error {
	if ref == (LockRef{}) {
		return nil
	}
	j, _, err := r.LoadJournal(ctx)
	if errors.Is(err, ErrMissing) {
		return r.requireEmpty(ctx)
	}
	if err != nil {
		return err
	}
	entry := j.Clouds[ref.cloud]
	if j.Revision != revision || entry == nil || entry.Stages[ref.root] == "" {
		return fmt.Errorf("%w: lock recovery requires the recorded checkout and Terraform root", ErrTeardown)
	}
	root, err := r.Root(ref.cloud, ref.root)
	if err != nil {
		return err
	}
	return root.release(ctx, ref.id)
}

func (r Root) release(ctx context.Context, expected string) error {
	key := r.stateKey() + lockSuffix
	objects, err := r.run.store.list(ctx, key)
	if err != nil || objects[key] == "" {
		return err
	}
	id, tag, err := r.run.store.readLock(ctx, r.stateKey())
	if err != nil {
		return fmt.Errorf("read the %s %s lock: %w", r.cloud, r.name, err)
	}
	if id != expected || tag != objects[key] {
		return fmt.Errorf("%w: %s %s has a different lock", ErrChanged, r.cloud, r.name)
	}
	return r.run.store.remove(ctx, key, tag)
}

func (s Store) readLock(ctx context.Context, stateKey string) (id, tag string, err error) {
	raw, tag, err := s.get(ctx, stateKey+lockSuffix)
	if err != nil {
		return "", "", err
	}
	var lock struct {
		ID   string `json:"ID"`   //nolint:tagliatelle // Terraform lock metadata
		Path string `json:"Path"` //nolint:tagliatelle // Terraform lock metadata
	}
	if jsonv2.Unmarshal(raw, &lock) != nil || !lockID.MatchString(lock.ID) || lock.Path != s.settings.Bucket+"/"+stateKey {
		return "", "", fmt.Errorf("%w: lock metadata does not identify the expected state", ErrRecovery)
	}
	return lock.ID, tag, nil
}

func (r Run) locked(ctx context.Context, stateKey string) error {
	root, _ := strings.CutSuffix(strings.TrimPrefix(stateKey, r.prefix()), "/"+terraform.StateFile)
	id, _, err := r.store.readLock(ctx, stateKey)
	if err != nil {
		return fmt.Errorf("%w: %s is locked and its lock could not be verified: %w", ErrTeardown, root, err)
	}
	return fmt.Errorf("%w: %s is locked; after confirming the previous process stopped, retry with --unlock=%s=%s",
		ErrTeardown, root, root, id)
}
