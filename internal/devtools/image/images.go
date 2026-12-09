package image

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"regexp"
	"slices"
)

// ImagesSchema is the version of images.json this package reads and
// writes.
const ImagesSchema = 1

// Images is images.json: each bake target built, by name, and what it
// built. A pushed target's value is its repository pinned by the index
// digest; a loaded target's is the image ID in the daemon.
type Images struct {
	Schema int               `json:"schema"`
	Images map[string]string `json:"images"`
}

var (
	// imageID is a loaded image's value, and pinned a pushed one's.
	imageID = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	pinned  = regexp.MustCompile(`^[^@\s]+@sha256:[0-9a-f]{64}$`)
)

// validImage reports whether v is an image ID or a reference pinned by
// digest; a tag can move, so images.json holds neither a tag nor a
// reference without a digest.
func validImage(v string) bool { return imageID.MatchString(v) || pinned.MatchString(v) }

// ReadImages reads the images.json at path, refusing a key it does not
// know, another schema and a value that is neither an image ID nor pinned
// by digest.
func ReadImages(path string) (Images, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // the images.json the caller names
	if err != nil {
		return Images{}, fmt.Errorf("%w: %w", ErrImage, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var im Images
	if err := dec.Decode(&im); err != nil {
		return Images{}, fmt.Errorf("%w: %s: %w", ErrImage, path, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Images{}, fmt.Errorf("%w: %s holds more than one JSON value", ErrImage, path)
	}
	if im.Schema != ImagesSchema {
		return Images{}, fmt.Errorf("%w: %s has schema %d; this tool reads schema %d", ErrImage, path, im.Schema, ImagesSchema)
	}
	for _, name := range slices.Sorted(maps.Keys(im.Images)) {
		if !validImage(im.Images[name]) {
			return Images{}, fmt.Errorf("%w: %s: %s is %q, neither an image ID nor a reference pinned by digest",
				ErrImage, path, name, im.Images[name])
		}
	}
	return im, nil
}

// Write writes im to path as two-space indented JSON with its keys sorted
// and a trailing newline, readable by everyone.
func (im Images) Write(path string) error {
	raw, err := json.MarshalIndent(im, "", "  ")
	if err != nil {
		return fmt.Errorf("%w: images.json: %w", ErrImage, err)
	}
	if err := os.WriteFile(path, append(raw, '\n'), 0o644); err != nil { //nolint:gosec // images.json names public references
		return fmt.Errorf("%w: %w", ErrImage, err)
	}
	return nil
}
