// Command program is the instrumented binary whose coverage the fake
// cloud's server instances write: go build -cover -covermode=atomic, run
// once with GOCOVERDIR=../server.
package main

import "os"

func main() {
	if len(os.Args) > 1 {
		os.Exit(1)
	}
}
