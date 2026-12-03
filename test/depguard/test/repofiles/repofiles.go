// Package repofiles breaks test-repofiles by importing an internal
// package and the acceptance suite, and the read ban with an os.ReadFile
// outside a _test.go file: the ban covers every package under test/.
package repofiles

import (
	"os"

	_ "github.com/weaveplatform/infraweave/internal/kernel"
	_ "github.com/weaveplatform/infraweave/test/acceptance"
)

func Read(p string) ([]byte, error) { return os.ReadFile(p) }
