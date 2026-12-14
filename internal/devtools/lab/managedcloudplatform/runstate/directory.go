package runstate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

// Directory is the store that keeps each key as a file below the
// directory it names, <directory>/runs/<owner>/…, each readable by its
// owner alone. Every stage stays on the local backend, so the store keeps
// a copy of its state.
type Directory string

// file is key's file, once key is below runs/<owner>/.
func (d Directory) file(key string) (string, error) {
	if err := checkKey(key); err != nil {
		return "", err
	}
	return filepath.Join(string(d), filepath.FromSlash(key)), nil
}

// Backend is nil, the local backend: the directory store holds no state
// of Terraform's own.
func (Directory) Backend(key, _ string) ([]string, error) {
	if err := checkKey(key); err != nil {
		return nil, err
	}
	return nil, nil
}

// Put writes data at key's file, creating its directories.
func (d Directory) Put(_ context.Context, key string, data []byte) error {
	file, err := d.file(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return fmt.Errorf("run state: %w", err)
	}
	if err := evidence.WritePrivate(file, data); err != nil {
		return fmt.Errorf("run state: %w", err)
	}
	return nil
}

// Get reads key's file; a file that does not exist is not found.
func (d Directory) Get(_ context.Context, key string) ([]byte, bool, error) {
	file, err := d.file(key)
	if err != nil {
		return nil, false, err
	}
	data, err := os.ReadFile(file) //nolint:gosec // a file below the store's own directory
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("run state: %w", err)
	}
	return data, true, nil
}

// Owners are the directories below runs/ named as owners are.
func (d Directory) Owners(context.Context) ([]string, error) {
	entries, err := os.ReadDir(filepath.Join(string(d), filepath.FromSlash(Prefix)))
	if errors.Is(err, os.ErrNotExist) {
		return []string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("run state: %w", err)
	}
	owners := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() && journal.CheckOwner(e.Name()) == nil {
			owners = append(owners, e.Name())
		}
	}
	slices.Sort(owners)
	return owners, nil
}

// Delete removes runs/<owner>/ and everything below it.
func (d Directory) Delete(_ context.Context, owner string) error {
	if err := journal.CheckOwner(owner); err != nil {
		return fmt.Errorf("run state: %w", err)
	}
	if err := os.RemoveAll(filepath.Join(string(d), filepath.FromSlash(OwnerKey(owner)))); err != nil {
		return fmt.Errorf("run state: %w", err)
	}
	return nil
}

// Probe writes, reads back and removes runs/<owner>/preflight.
func (d Directory) Probe(ctx context.Context, owner string) error {
	return probe(ctx, d, owner, func(_ context.Context, key string) error {
		file, err := d.file(key)
		if err == nil {
			err = os.Remove(file)
		}
		if err != nil {
			return fmt.Errorf("run state: %w", err)
		}
		return nil
	})
}
