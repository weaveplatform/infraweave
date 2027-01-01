package resources

import (
	"io/fs"
	"os"
	"syscall"
)

func root() fs.FS { return os.DirFS("/") }

func disk(dir string) (used, total int64, err error) {
	var s syscall.Statfs_t
	if err := syscall.Statfs(dir, &s); err != nil {
		return 0, 0, err //nolint:wrapcheck // Read names the directory
	}
	size := int64(s.Bsize)                                             //nolint:unconvert // its type differs by architecture
	return int64(s.Blocks-s.Bfree) * size, int64(s.Blocks) * size, nil //nolint:gosec // no disk has 2^63 bytes
}
