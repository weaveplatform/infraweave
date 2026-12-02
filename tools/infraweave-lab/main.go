// Command infraweave-lab reads and runs the lab's acceptance suites.
// Logic lives in internal/devtools/lab.
package main

import (
	"os"

	"github.com/weaveplatform/infraweave/internal/devtools/lab"
)

func main() { os.Exit(lab.Execute()) }
