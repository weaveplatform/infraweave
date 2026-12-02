// Package repofiles breaks test-repofiles by importing an internal
// package and the acceptance suite. Its os.ReadFile goes unreported: the
// read ban covers _test.go files, not the test support code under test/.
package repofiles

import (
	"os"

	_ "github.com/weaveplatform/infraweave/internal/kernel"
	_ "github.com/weaveplatform/infraweave/test/acceptance"
)

// Read reads p as any code may.
func Read(p string) ([]byte, error) { return os.ReadFile(p) }
