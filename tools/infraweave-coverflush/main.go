// Command infraweave-coverflush moves a -cover infraweave's coverage out
// of a container that has no shell; only the -cover images hold it.
// Logic lives in internal/devtools/coverflush.
package main

import (
	"os"

	"github.com/weaveplatform/infraweave/internal/devtools/coverflush"
)

func main() { os.Exit(coverflush.Execute()) }
