// Command cov runs the packages its arguments name, so a test can give
// each run's coverage to one feature.
package main

import (
	"fmt"
	"os"

	"example.com/cov/a"
	"example.com/cov/b"
	"example.com/cov/c"
)

func main() {
	for _, arg := range os.Args[1:] {
		switch arg {
		case "a":
			fmt.Println(a.Run())
		case "b":
			fmt.Println(b.Run())
		case "c":
			fmt.Println(c.Run())
		}
	}
}
