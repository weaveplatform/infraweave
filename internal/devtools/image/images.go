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

// ErrNotPushed reports a target an images.json does not hold as a
// registry reference.
var ErrNotPushed = errors.New("image: not a pushed image")

// Pushed returns target's registry reference, <repository>@sha256:<index
// digest>: what a deployment on another machine pulls. It refuses a
// target the file does not hold and a local image ID, naming the target.
func (im Images) Pushed(target string) (string, error) {
	v, ok := im.Images[target]
	if !ok {
		return "", fmt.Errorf("%w: images.json holds no %s", ErrNotPushed, target)
	}
	if !pinned.MatchString(v) {
		return "", fmt.Errorf("%w: %s is a local image ID, not a registry reference", ErrNotPushed, target)
	}
	return v, nil
}

// MergeImages joins files written by separate bakes. It refuses one
// target with two different values.
func MergeImages(files ...Images) (Images, error) {
	merged := Images{Schema: ImagesSchema, Images: map[string]string{}}
	for _, f := range files {
		for _, name := range slices.Sorted(maps.Keys(f.Images)) {
			v := f.Images[name]
			if had, ok := merged.Images[name]; ok && had != v {
				return Images{}, fmt.Errorf("%w: %s has two values: %s and %s", ErrImage, name, had, v)
			}
			merged.Images[name] = v
		}
	}
	return merged, nil
}
