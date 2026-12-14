package runnerimage

import (
	"encoding/json"
	"fmt"
	"os"
)

// Entry is one published runner image: its reference pinned by index
// digest, its release tag, each platform's manifest digest, and the kind,
// tool version, recipe and source revision it was built from.
type Entry struct {
	Reference string            `json:"reference"`
	Tag       string            `json:"tag"`
	Platforms map[string]string `json:"platforms"`
	Kind      string            `json:"kind"`
	Version   string            `json:"version"`
	Recipe    string            `json:"recipe"`
	Source    string            `json:"source"`
}

// Lock is images.lock.json, the record of the published runner images: each
// kind's default image, and the images of the approved other versions.
type Lock struct {
	Schema   int              `json:"schema"`
	Images   map[string]Entry `json:"images"`
	Releases []Entry          `json:"releases"`
}

// ReadLock reads the lock at path.
func ReadLock(path string) (Lock, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // the lock the caller names
	if err != nil {
		return Lock{}, fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	var l Lock
	if err := json.Unmarshal(raw, &l); err != nil {
		return Lock{}, fmt.Errorf("%w: %s: %w", ErrRunnerImage, path, err)
	}
	return l, nil
}
