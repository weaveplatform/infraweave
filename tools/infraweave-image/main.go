// Command infraweave-image builds, checks and describes infraweave's
// images from deploy/docker-bake.hcl. Logic lives in
// internal/devtools/image.
package main

import (
	"os"

	"github.com/weaveplatform/infraweave/internal/devtools/image/cli"
)

func main() { os.Exit(cli.Execute()) }
