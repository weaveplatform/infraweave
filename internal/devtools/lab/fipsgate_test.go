package lab

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/revision"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

func TestUnitFIPSGateRecordsTheRunAndTheCheckoutGitNames(t *testing.T) {
	tl, _ := labTools(t, repository(t))
	// The last of a repeated variable wins, as it does for a command
	// infraweave-lab starts.
	tl.environ = func() []string {
		return []string{"PR_HEAD=head", "PR_BASE=base", "GITHUB_RUN_ID=7", "GITHUB_RUN_ATTEMPT=1", "GITHUB_RUN_ID=8"}
	}
	started := filepath.Join(t.TempDir(), "started")
	if err := os.WriteFile(started, []byte(strconv.FormatInt(time.Now().Unix(), 10)), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "validation")
	record := []string{"fips-gate", "record", "--shard", "unit", "--status", "success", "--started", started, "--directory", dir}
	if _, errOut, code := runWith(t, tl, record...); code != 0 {
		t.Fatalf("record: %s", errOut)
	}
	raw, err := repofiles.Read(t, filepath.Join(dir, revision.File))
	if err != nil {
		t.Fatal(err)
	}
	var src revision.Source
	commit := "0123456789abcdef0123456789abcdef01234567"
	if err := json.Unmarshal(raw, &src); err != nil ||
		src != (revision.Source{Head: "head", Base: "base", Checkout: commit, Tree: commit, Run: "8", Attempt: 1}) {
		t.Errorf("revision %s: %v", raw, err)
	}
	tl.environ = func() []string {
		return []string{
			"PR_HEAD=head",
			"PR_BASE=base",
			"GITHUB_RUN_ID=8",
			"GITHUB_RUN_ATTEMPT=1",
			`FIPS_CHILDREN={"fips-unit":{"result":"success"},"fips-tests":{"result":"skipped"}}`,
		}
	}
	out, errOut, code := runWith(t, tl, "fips-gate", "check", "--directory", dir, "--matrix", `{"include":[]}`, "--everything=false")
	if code != 0 || !strings.HasPrefix(out, "Certified FIPS passed all 1 required shards\nunit: ") || !strings.HasSuffix(out, "s; attempt 1\n") {
		t.Errorf("check: %d\n%s\n%s", code, out, errOut)
	}
	tl.commands = failing{}
	if _, errOut, code := runWith(t, tl, "fips-gate", "check", "--directory", dir, "--matrix", `{"include":[]}`); code != 1 || !strings.Contains(errOut, "git") {
		t.Errorf("check without git: %d %s", code, errOut)
	}
	tl.dir = t.TempDir()
	if _, errOut, code := runWith(t, tl, record...); code != 1 || !strings.Contains(errOut, "go.mod") {
		t.Errorf("record outside the repository: %d %s", code, errOut)
	}
}

func TestUnitRevisionRecordWritesWhatFIPSGateRecordWrites(t *testing.T) {
	tl, _ := labTools(t, repository(t))
	tl.environ = func() []string {
		return []string{"PR_HEAD=head", "PR_BASE=", "GITHUB_RUN_ID=8", "GITHUB_RUN_ATTEMPT=1"}
	}
	dir := filepath.Join(t.TempDir(), "validation")
	if _, errOut, code := runWith(t, tl, "revision", "record", "--directory", dir); code != 0 {
		t.Fatalf("revision record: %s", errOut)
	}
	raw, err := repofiles.Read(t, filepath.Join(dir, revision.File))
	if err != nil {
		t.Fatal(err)
	}
	var src revision.Source
	commit := "0123456789abcdef0123456789abcdef01234567"
	if err := json.Unmarshal(raw, &src); err != nil ||
		src != (revision.Source{Head: "head", Checkout: commit, Tree: commit, Run: "8", Attempt: 1}) {
		t.Errorf("revision %s: %v", raw, err)
	}
	tl.commands = failing{}
	if _, errOut, code := runWith(t, tl, "revision", "record", "--directory", dir); code != 1 || !strings.Contains(errOut, "git rev-parse HEAD") {
		t.Errorf("record without git: %d %s", code, errOut)
	}
}
