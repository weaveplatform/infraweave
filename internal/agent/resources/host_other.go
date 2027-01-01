//go:build !linux

package resources

import (
	"errors"
	"io/fs"
)

func root() fs.FS { return nil }

func disk(string) (used, total int64, err error) { return 0, 0, errors.ErrUnsupported }
