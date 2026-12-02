// Package repofiles breaks test-repofiles by importing an internal
// package and the acceptance suite. Its os.ReadFile is not a _test.go
// read, so the read ban leaves it alone.
package repofiles

import (
	"os"

	_ "github.com/weaveplatform/infraweave/internal/kernel"
	_ "github.com/weaveplatform/infraweave/test/acceptance"
)

func Read(p string) ([]byte, error) { return os.ReadFile(p) }
