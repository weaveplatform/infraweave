package command

import (
	"io"
	"os"
	"regexp"
	"strings"
)

// activityTail is how much of a log's end LastActivity reads.
const activityTail = 4096

// activity matches the line Terraform prints for a resource it is working
// on, such as "module.workers.helm_release.workers: Still creating...".
var activity = regexp.MustCompile(`^([\w.\[\]"-]+): (Still \w+|Creating|Destroying|Modifying|Reading)`)

// LastActivity returns " (<resource>: <activity>)" for the last resource
// the log at path reports Terraform working on, such as
// " (module.workers.helm_release.workers: still creating)", or "" when its
// last 4 KiB name none or it cannot be read.
func LastActivity(path string) string {
	if path == "" {
		return ""
	}
	f, err := os.Open(path) //nolint:gosec // infraweave-lab reads the log of a command it runs
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return ""
	}
	start := max(0, end-activityTail)
	tail := make([]byte, end-start)
	if _, err := f.ReadAt(tail, start); err != nil && err != io.EOF {
		return ""
	}
	lines := strings.Split(strings.ToValidUTF8(string(tail), "�"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if m := activity.FindStringSubmatch(strings.TrimRight(lines[i], "\r")); m != nil {
			return " (" + m[1] + ": " + strings.ToLower(m[2]) + ")"
		}
	}
	return ""
}
