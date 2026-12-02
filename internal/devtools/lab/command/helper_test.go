package command

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"testing"
	"time"
)

// helperEnv selects what the test binary does when a test runs it as a
// command: one of the helpers below.
const helperEnv = "INFRAWEAVE_LAB_COMMAND_HELPER"

// helpers are the commands the test binary stands in for, by name. The
// Unix tests add those that need process groups.
var helpers = map[string]func(){
	"print": func() {
		_, _ = fmt.Fprint(os.Stdout, "out\n")
		_, _ = fmt.Fprint(os.Stderr, "err\n")
		code, _ := strconv.Atoi(os.Getenv("INFRAWEAVE_LAB_COMMAND_EXIT"))
		os.Exit(code)
	},
	"echo": func() {
		_, _ = io.Copy(os.Stdout, os.Stdin)
		os.Exit(0)
	},
	"sleep": func() {
		_, _ = fmt.Fprintln(os.Stdout, "ready")
		<-time.After(time.Minute)
		os.Exit(0)
	},
}

// TestUnitHelperProcess is not a test: the command tests run this binary
// as the command they start.
func TestUnitHelperProcess(*testing.T) {
	if h, ok := helpers[os.Getenv(helperEnv)]; ok {
		h()
	}
}

// helper is a Spec that runs the helper named mode.
func helper(t *testing.T, mode string) Spec {
	t.Helper()
	return Spec{
		Path: os.Args[0],
		Args: []string{"-test.run=^TestUnitHelperProcess$"},
		Env:  append(os.Environ(), helperEnv+"="+mode),
	}
}

// ready waits for the helper writing to r to print its first line.
func ready(t *testing.T, r io.Reader) {
	t.Helper()
	line, err := bufio.NewReader(r).ReadString('\n')
	if err != nil || line != "ready\n" {
		t.Fatalf("helper's first line = %q, %v", line, err)
	}
}
