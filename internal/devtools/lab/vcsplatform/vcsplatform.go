package vcsplatform

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/dockerservices"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// fileLimit is the largest VCS lab file Section reads.
const fileLimit = 64 << 10

// ErrFile is returned for a VCS lab file Section cannot use.
var ErrFile = errors.New("the VCS lab file")

// New returns the vcs platform of s for the repository at repo: the
// dockerservices platform, whose manifest carries the vcs section of the
// VCS lab file at file.
func New(s dockerservices.Settings, repo, file string) *dockerservices.Platform {
	p := dockerservices.New(s, repo)
	p.VCS = File(file)
	return p
}

// File is the path of a VCS lab file: the vcs section of a run's manifest
// as JSON, written once the provider's root is applied and its webhook
// path is open.
type File string

var _ dockerservices.VCS = File("")

// Section reads the file's vcs section. It refuses an empty path, a file
// over 64 KiB, an unknown key, anything after the section, and a section
// a manifest would refuse.
func (f File) Section() (deployment.VCS, error) {
	if f == "" {
		return deployment.VCS{}, fmt.Errorf("%w: platform vcs reads its vcs section from the file --vcs names, and none is named", ErrFile)
	}
	h, err := os.Open(string(f))
	if err != nil {
		return deployment.VCS{}, fmt.Errorf("%w: %w", ErrFile, err)
	}
	defer func() { _ = h.Close() }()
	raw, err := io.ReadAll(io.LimitReader(h, fileLimit+1))
	if err != nil {
		return deployment.VCS{}, fmt.Errorf("%w %s: %w", ErrFile, f, err)
	}
	if len(raw) > fileLimit {
		return deployment.VCS{}, fmt.Errorf("%w %s: larger than 64 KiB", ErrFile, f)
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	var v deployment.VCS
	if err := decoder.Decode(&v); err != nil {
		return deployment.VCS{}, fmt.Errorf("%w %s: %w", ErrFile, f, err)
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return deployment.VCS{}, fmt.Errorf("%w %s: more than one JSON value", ErrFile, f)
	}
	if err := v.Validate(); err != nil {
		return deployment.VCS{}, fmt.Errorf("%w %s: %w", ErrFile, f, err)
	}
	return v, nil
}
