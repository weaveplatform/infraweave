// Command gomoddownload downloads the modules the build, the tests and the
// go run tools need, retrying a dropped connection to the module proxy. It
// takes the package@version tools as arguments; make mod-download runs it.
// Logic lives in internal/devtools/gomoddownload, which imports the standard
// library alone, so the command runs before any module is in the cache.
package main

import (
	"context"
	"os"

	"github.com/weaveplatform/infraweave/internal/devtools/gomoddownload"
)

func main() {
	if err := gomoddownload.Download(context.Background(), gomoddownload.Settings{Tools: os.Args[1:], Stderr: os.Stderr}); err != nil {
		os.Exit(1)
	}
}
