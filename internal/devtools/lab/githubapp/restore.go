package githubapp

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
)

// JournalPattern matches the cleanup journals LeaseHook's callers write in
// a journal directory.
const JournalPattern = "app-hook-*.json"

// Hooks returns the client of the App with appID and its private key.
type Hooks func(appID string, privateKey []byte) (AppHooks, error)

// RestoreAll restores the App hook of every journal in directory and
// returns every failure. A directory without journals needs no client and
// restores nothing.
func RestoreAll(ctx context.Context, directory string, hooks Hooks, appID string, privateKey []byte) error {
	files, err := filepath.Glob(filepath.Join(directory, JournalPattern))
	if err != nil {
		return fmt.Errorf("%w: list cleanup journals", ErrHook)
	}
	if len(files) == 0 {
		return nil
	}
	client, err := hooks(appID, privateKey)
	if err != nil {
		return err
	}
	var failures error
	for _, file := range files {
		failures = errors.Join(failures, RestoreHook(ctx, client, file))
	}
	return failures
}
