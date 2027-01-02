package fipsgate_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/fipsgate"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/revision"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// gate runs fips-gate with args, flags read as the settings, in a checkout
// at root whose run is source's.
func gate(t *testing.T, root string, env map[string]string, args ...string) (string, error) {
	t.Helper()
	load := func(cmd *cobra.Command) (fipsgate.Settings, error) {
		var s fipsgate.Settings
		f := cmd.Flags()
		s.Directory, _ = f.GetString("directory")
		s.Shard, _ = f.GetString("shard")
		s.Status, _ = f.GetString("status")
		s.Started, _ = f.GetString("started")
		s.Matrix, _ = f.GetString("matrix")
		s.Unit, _ = f.GetBool("unit")
		s.Everything, _ = f.GetBool("everything")
		return s, nil
	}
	tools := fipsgate.Tools{
		Getenv: func(k string) string {
			if v, ok := env[k]; ok {
				return v
			}
			return map[string]string{"PR_HEAD": "head", "PR_BASE": "base", "GITHUB_RUN_ID": "42", "GITHUB_RUN_ATTEMPT": "2"}[k]
		},
		Git: func(_ context.Context, args ...string) (string, error) {
			return map[string]string{"HEAD": "merge", "HEAD^{tree}": "tree"}[args[len(args)-1]], nil
		},
		Root: func() (string, error) { return root, nil },
		Now:  func() time.Time { return time.Unix(1_800_000_000, 0) },
	}
	cmd := fipsgate.NewCommand(load, tools)
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	cmd.SetArgs(args)
	err := cmd.Execute()
	return out.String(), err
}

func childrenEnv(t *testing.T, kids map[string]string) map[string]string {
	t.Helper()
	needs := map[string]map[string]string{}
	for k, v := range kids {
		needs[k] = map[string]string{"result": v}
	}
	raw, err := json.Marshal(needs)
	if err != nil {
		t.Fatal(err)
	}
	return map[string]string{"FIPS_CHILDREN": string(raw)}
}

func TestUnitCheckWritesTheSummaryAndFailsForMissingWork(t *testing.T) {
	dir := t.TempDir()
	for _, r := range receipts() {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		put(t, filepath.Join(dir, "fips-result-"+r.Shard+"-2", fipsgate.ReceiptFile), string(raw))
	}
	m, err := json.Marshal(matrix())
	if err != nil {
		t.Fatal(err)
	}
	env := childrenEnv(t, children())
	out, err := gate(t, t.TempDir(), env, "check", "--directory", dir, "--matrix", string(m))
	if err != nil || !strings.HasPrefix(out, "Certified FIPS passed all 3 required shards\n") || !strings.Contains(out, "core: 1s; attempt 2\n") {
		t.Fatalf("check = %q, %v", out, err)
	}
	raw, err := repofiles.Read(t, filepath.Join(dir, fipsgate.SummaryFile))
	if err != nil {
		t.Fatal(err)
	}
	var s fipsgate.Summary
	if err := json.Unmarshal(raw, &s); err != nil || !s.Passed || len(s.Shards) != 3 {
		t.Errorf("summary %s: %v", raw, err)
	}
	if err := os.Remove(filepath.Join(dir, "fips-result-core-2", fipsgate.ReceiptFile)); err != nil {
		t.Fatal(err)
	}
	if out, err := gate(t, t.TempDir(), env, "check", "--directory", dir, "--matrix", string(m)); !errors.Is(err, fipsgate.ErrGate) ||
		strings.Contains(out, "Certified FIPS passed") {
		t.Errorf("check without core's receipt = %q, %v", out, err)
	}
}

func TestUnitCheckOfAnEmptySelectionSaysSo(t *testing.T) {
	env := childrenEnv(t, map[string]string{"fips-unit": "skipped", "fips-tests": "skipped"})
	out, err := gate(t, t.TempDir(), env, "check", "--directory", t.TempDir(), "--matrix", `{"include":[]}`, "--unit=false", "--everything=false")
	if err != nil || out != "Certified FIPS: the test selection selects no FIPS shard\n" {
		t.Errorf("check = %q, %v", out, err)
	}
}

func TestUnitCheckRefusesWhatItCannotRead(t *testing.T) {
	dir := t.TempDir()
	env := childrenEnv(t, children())
	for name, tc := range map[string]struct {
		env  map[string]string
		args []string
	}{
		"no matrix":          {env, []string{"check", "--directory", dir}},
		"a matrix not JSON":  {env, []string{"check", "--directory", dir, "--matrix", "{"}},
		"no FIPS_CHILDREN":   {map[string]string{"FIPS_CHILDREN": ""}, []string{"check", "--directory", dir, "--matrix", "{}"}},
		"no directory":       {env, []string{"check", "--directory", filepath.Join(dir, "absent"), "--matrix", "{}"}},
		"no run":             {map[string]string{"FIPS_CHILDREN": env["FIPS_CHILDREN"], "GITHUB_RUN_ID": ""}, []string{"check", "--directory", dir, "--matrix", "{}"}},
		"a receipt not JSON": {env, []string{"check", "--directory", receiptDir(t, "{"), "--matrix", "{}"}},
	} {
		if _, err := gate(t, t.TempDir(), tc.env, tc.args...); !errors.Is(err, fipsgate.ErrGate) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func receiptDir(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	put(t, filepath.Join(dir, "a", fipsgate.ReceiptFile), content)
	return dir
}

func TestUnitRecordWritesTheReceiptAndTheRevision(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	root, started := checkout(t, now)
	dir := filepath.Join(t.TempDir(), "validation")
	if _, err := gate(t, root, nil, "record", "--shard", "unit", "--status", "success", "--started", started, "--directory", dir); err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, filepath.Join(dir, fipsgate.ReceiptFile))
	if err != nil {
		t.Fatal(err)
	}
	r, err := fipsgate.DecodeReceipt(raw)
	if err != nil || r.Shard != "unit" || r.Seconds != 3 || r.Source != source {
		t.Errorf("receipt %s: %v", raw, err)
	}
	if !strings.HasPrefix(string(raw), "{\n  \"schema\": 1,\n  \"shard\": \"unit\",\n  \"status\": \"success\",\n  \"head\": \"head\",") {
		t.Errorf("receipt layout %s", raw)
	}
	raw, err = repofiles.Read(t, filepath.Join(dir, revision.File))
	if err != nil {
		t.Fatal(err)
	}
	var src revision.Source
	if err := json.Unmarshal(raw, &src); err != nil || src != source {
		t.Errorf("revision %s: %v", raw, err)
	}
	if _, err := gate(t, root, nil, "record", "--shard", "core", "--status", "success", "--started", started, "--directory", dir); !errors.Is(err, fipsgate.ErrGate) {
		t.Errorf("a passing parallel job partition without its report: %v", err)
	}
	if _, err := gate(t, root, nil, "record", "--shard", "unit", "--directory", dir); !errors.Is(err, fipsgate.ErrGate) {
		t.Errorf("without --status and --started: %v", err)
	}
	if _, err := gate(
		t,
		root,
		map[string]string{"PR_HEAD": ""},
		"record",
		"--shard",
		"unit",
		"--status",
		"success",
		"--started",
		started,
		"--directory",
		dir,
	); !errors.Is(
		err,
		fipsgate.ErrGate,
	) {
		t.Errorf("without PR_HEAD: %v", err)
	}
	file := filepath.Join(t.TempDir(), "file")
	put(t, file, "")
	if _, err := gate(
		t,
		root,
		nil,
		"record",
		"--shard",
		"unit",
		"--status",
		"success",
		"--started",
		started,
		"--directory",
		filepath.Join(file, "below"),
	); !errors.Is(
		err,
		fipsgate.ErrGate,
	) {
		t.Errorf("a directory below a file: %v", err)
	}
}

func TestUnitFIPSGateAloneShowsItsHelp(t *testing.T) {
	if out, err := gate(t, t.TempDir(), nil); err != nil || !strings.Contains(out, "record") || !strings.Contains(out, "check") {
		t.Errorf("fips-gate = %q, %v", out, err)
	}
}
