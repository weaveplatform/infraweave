// Package api breaks the time.Sleep ban, which covers every file under
// test/, acceptance-areas, by importing another area's steps, and devtools,
// by importing specref from internal/devtools: the suite's steps read the
// references through test/specref. It passes api-packages, which no package
// of the acceptance suite is held to, with an import a domain's api package
// would be refused.
package api

import (
	"time"

	_ "github.com/weaveplatform/infraweave/internal/devtools/specref"
	_ "github.com/weaveplatform/infraweave/internal/platform/outboxutil"
	_ "github.com/weaveplatform/infraweave/test/acceptance/internal/steps/auth"
)

// Wait breaks the time.Sleep ban outside a _test.go file.
func Wait() {
	time.Sleep(time.Millisecond)
}
