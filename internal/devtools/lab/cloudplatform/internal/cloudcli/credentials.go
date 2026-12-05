package cloudcli

import (
	"os"
	"path/filepath"
)

// PrivateCredentialPath checks an absolute, owner-only credential file or
// directory without opening it or accepting a final symlink.
func PrivateCredentialPath(path string, directory bool) bool {
	if !filepath.IsAbs(path) {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Perm()&0o077 != 0 {
		return false
	}
	if directory {
		return info.IsDir()
	}
	return info.Mode().IsRegular()
}
