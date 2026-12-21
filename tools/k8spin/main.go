// Command k8spin prints, one per line, the module@vMAJOR.MINOR queries that
// hold the k8s.io modules in go.mod at the Kubernetes minor of the Helm
// go.mod it is given. deps-refresh.yml passes each to go get.
//
//	k8spin go.mod path/to/helm/go.mod
package main

import (
	"fmt"
	"os"

	"github.com/weaveplatform/infraweave/internal/devtools/k8spin"
)

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: k8spin go.mod helm-go.mod")
		os.Exit(2)
	}
	if err := run(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "k8spin:", err)
		os.Exit(1)
	}
}

func run(repoPath, helmPath string) error {
	repo, err := os.ReadFile(repoPath) //nolint:gosec // the workflow names both paths
	if err != nil {
		return err
	}
	helm, err := os.ReadFile(helmPath) //nolint:gosec // the workflow names both paths
	if err != nil {
		return err
	}
	pins, err := k8spin.Pins(repo, helm)
	if err != nil {
		return err
	}
	for _, p := range pins {
		fmt.Println(p)
	}
	return nil
}
