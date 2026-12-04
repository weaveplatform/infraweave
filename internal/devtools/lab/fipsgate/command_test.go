package fipsgate

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnitFIPSCommandsRecordAndCheckProof(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, args := range [][]string{
		{"init", "--quiet"},
		{"-c", "user.name=FIPS test", "-c", "user.email=fips@example.test", "commit", "--quiet", "--allow-empty", "--no-gpg-sign", "-m", "fixture"},
	} {
		if out, err := exec.CommandContext(t.Context(), "git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	t.Setenv("PR_HEAD", "test-head")
	t.Setenv("PR_BASE", "test-base")
	t.Setenv("GITHUB_RUN_ID", "12")
	t.Setenv("GITHUB_RUN_ATTEMPT", "1")
	t.Setenv("FIPS_CHILDREN", `{"fips-unit":{"result":"success"},"fips-tests":{"result":"success"}}`)
	if out, err := runFIPSCommand(t); err != nil || !strings.Contains(out, "records which") {
		t.Fatalf("help: %v\n%s", err, out)
	}
	writeFIPSFixture(t, "started", "1\n")
	writeFIPSFixture(t, "cover/accept/cucumber.json", `[{"uri":"features/core.feature","elements":[{"type":"scenario","steps":[{"result":{"status":"passed"}}]}]}]`)
	writeFIPSFixture(t, "cover/native/fips-output.jsonl", "application output\n"+
		`{"Test":"OtherTest","Output":"ignored"}`+"\n"+
		`{"Test":"TestAccRuntimeCryptoMode","Output":"    fips_test.go:46: `+cryptoModePrefix+`1.0\n"}`+"\n")
	for _, shard := range []string{"unit", "core", "native"} {
		if _, err := runFIPSCommand(t, "record", "--directory", filepath.Join("receipts", shard),
			"--shard", shard, "--status", "success", "--started", "started"); err != nil {
			t.Fatalf("record %s: %v", shard, err)
		}
	}
	args := []string{"check", "--directory", "receipts", "--matrix", fullMatrix}
	if _, err := runFIPSCommand(t, "check", "--directory", "receipts", "--matrix", "malformed"); err == nil {
		t.Fatal("check accepted a malformed matrix")
	}
	if out, err := runFIPSCommand(t, args...); err != nil || !strings.Contains(out, "passed all 3 required shards") {
		t.Fatalf("check: %v\n%s", err, out)
	}
	t.Setenv("GITHUB_RUN_ATTEMPT", "2")
	if _, err := runFIPSCommand(t, "record", "--directory", "receipts/current-native", "--shard", "native",
		"--status", "failure", "--started", "started"); err != nil {
		t.Fatal(err)
	}
	if _, err := runFIPSCommand(t, args...); err == nil || !strings.Contains(err.Error(), "latest execution of native") {
		t.Fatalf("check after failed retry: %v", err)
	}
	t.Setenv("GITHUB_RUN_ATTEMPT", "unknown")
	if _, err := runFIPSCommand(t, args...); err == nil {
		t.Fatal("check accepted an unknown run attempt")
	}
}

func TestUnitFIPSRecordRefusesMissingOrEmptyEvidence(t *testing.T) {
	t.Chdir(t.TempDir())
	src := source{Attempt: 1}
	o := recordOptions{directory: "receipts", started: "started", shard: "native", status: "success"}
	if err := o.record(src); err == nil {
		t.Fatal("record accepted missing start time")
	}
	writeFIPSFixture(t, "started", "yesterday")
	if err := o.record(src); err == nil {
		t.Fatal("record accepted invalid start time")
	}
	writeFIPSFixture(t, "started", "1")
	if err := o.record(src); err == nil {
		t.Fatal("record accepted missing native evidence")
	}
	writeFIPSFixture(t, "cover/native/fips-output.jsonl", `{"Test":"TestAccRuntimeCryptoMode","Output":"no mode"}`)
	if err := o.record(src); err == nil {
		t.Fatal("record accepted a cached log without the mode")
	}
	writeFIPSFixture(t, "cover/native/runtime-crypto-mode.txt", cryptoModePrefix+"1.0\n")
	if err := o.record(src); err != nil {
		t.Fatalf("record current native proof: %v", err)
	}
	o.shard = "core"
	if err := o.record(src); err == nil {
		t.Fatal("record accepted missing cucumber evidence")
	}
	writeFIPSFixture(t, "cover/accept/cucumber.json", "[]")
	if err := o.record(src); err == nil {
		t.Fatal("record accepted empty cucumber evidence")
	}
}

func runFIPSCommand(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := NewCommand()
	cmd.SetArgs(append([]string{}, args...))
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := cmd.ExecuteContext(t.Context())
	return out.String(), err
}

func writeFIPSFixture(t *testing.T, name, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}
