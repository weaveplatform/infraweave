package evidence_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// ids are one identity of each cloud, as a cloud run's inputs name them.
var ids = map[string]map[string]string{
	"aws": {"account_id": "123456789012", "region": "eu-west-1"},
	"azure": {
		"tenant_id": "11111111-1111-1111-1111-111111111111", "subscription_id": "22222222-2222-2222-2222-222222222222",
		"location": "westeurope", "resource_group_name": "iw-lab-workers",
	},
	"gcp": {"project_id": "iw-lab-project", "project_number": "987654321", "location": "europe-west1"},
}

func redactor() *evidence.Redactor {
	r := &evidence.Redactor{}
	for _, cloud := range []string{"aws", "azure", "gcp"} {
		r.Identifiers(ids[cloud])
	}
	return r
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Mode().Perm()
}

// Published evidence names no account: an ID that embeds an account reads
// [account_id], no redacted identifier is published, and the files are the
// owner's alone.
func TestUnitPublishedEvidenceNamesNoAccount(t *testing.T) {
	dir := t.TempDir()
	r := redactor()
	cleanup := map[string]any{
		"clouds": map[string]any{
			"aws":   map[string]any{"inventory": []map[string]string{{"kind": "cluster", "id": "arn:aws:eks:eu-west-1:123456789012:cluster/iw-workers"}}},
			"azure": map[string]any{"subscription": "/subscriptions/22222222-2222-2222-2222-222222222222", "tenant": "11111111-1111-1111-1111-111111111111"},
			"gcp":   map[string]any{"project": "projects/iw-lab-project", "number": "987654321"},
		},
		"passed": true,
	}
	if err := evidence.Publish(dir, "cleanup.json", cleanup, r); err != nil {
		t.Fatal(err)
	}
	if err := evidence.Publish(dir, "terraform.log", "apply in 123456789012 <&>", r); err != nil {
		t.Fatal(err)
	}
	var published strings.Builder
	for _, name := range []string{"cleanup.json", "terraform.log"} {
		path := filepath.Join(dir, evidence.Directory, name)
		raw, err := repofiles.Read(t, path)
		if err != nil {
			t.Fatal(err)
		}
		published.Write(raw)
		if runtime.GOOS != "windows" && mode(t, path) != 0o600 {
			t.Errorf("%s mode %o; want 0600", name, mode(t, path))
		}
	}
	if runtime.GOOS != "windows" && mode(t, filepath.Join(dir, evidence.Directory)) != 0o700 {
		t.Errorf("evidence directory mode %o; want 0700", mode(t, filepath.Join(dir, evidence.Directory)))
	}
	text := published.String()
	for _, want := range []string{
		"arn:aws:eks:eu-west-1:[account_id]:cluster/iw-workers", "/subscriptions/[subscription_id]",
		"projects/[project_id]", `"number": "[project_number]"`, "apply in [account_id] <&>", "}\napply",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("published evidence lacks %q:\n%s", want, text)
		}
	}
	for _, values := range ids {
		for _, key := range evidence.Redacted {
			if v, ok := values[key]; ok && strings.Contains(text, v) {
				t.Errorf("published evidence names %s %s", key, v)
			}
		}
	}
	if err := evidence.Publish(filepath.Join(dir, "missing", "deeper"), "x", "y", r); err == nil {
		t.Error("published below a missing directory")
	}
	if err := evidence.Publish(dir, "bad.json", func() {}, r); err == nil {
		t.Error("published a value JSON cannot encode")
	}
	if err := evidence.Publish(dir, "nil.txt", "kept as written", nil); err != nil {
		t.Errorf("a nil redactor: %v", err)
	}
}

// A key in any of the forms a log carries it never reaches evidence.
func TestUnitFailureDiagnosticsNeverPublishTheLabPrivateKey(t *testing.T) {
	key := "-----BEGIN PRIVATE KEY-----\nlocal-test-key\n-----END PRIVATE KEY-----\n"
	quoted, err := json.Marshal(key)
	if err != nil {
		t.Fatal(err)
	}
	representations := []string{key, string(quoted[1 : len(quoted)-1]), base64.StdEncoding.EncodeToString([]byte(key))}
	log := strings.Join(representations, "\n") + "\nresource creation failed"
	r := &evidence.Redactor{}
	r.Secret(key, "[redacted private key]")
	r.Secret("", "ignored")
	text := evidence.PrivateKeyBlock.ReplaceAllLiteralString(r.Redact(log), "[redacted private key]")
	dir := t.TempDir()
	if err := evidence.Publish(dir, "terraform.log", text, nil); err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, filepath.Join(dir, evidence.Directory, "terraform.log"))
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range representations {
		if strings.Contains(string(raw), v) {
			t.Errorf("published log carries %q", v)
		}
	}
	if !strings.Contains(string(raw), "resource creation failed") {
		t.Errorf("published log lost the failure: %s", raw)
	}
}

// Scrub removes every private key block, whatever its type, then redacts.
func TestUnitScrub(t *testing.T) {
	r := redactor()
	in := "before -----BEGIN EC PRIVATE KEY-----\nabc\n-----END EC PRIVATE KEY----- mid " +
		"-----BEGIN RSA PRIVATE KEY-----\ndef\n-----END RSA PRIVATE KEY----- account 123456789012"
	want := "before [redacted private key] mid [redacted private key] account [account_id]"
	if got := r.Scrub(in); got != want {
		t.Errorf("Scrub = %q; want %q", got, want)
	}
	var none *evidence.Redactor
	if got := none.Scrub("123456789012"); got != "123456789012" {
		t.Errorf("a nil redactor changed %q", got)
	}
	if _, err := r.RedactJSON(make(chan int)); err == nil {
		t.Error("RedactJSON encoded a channel")
	}
}

// A pattern replaces what its shape finds, after every value, in redacted text
// and in the lines and groups a progress prints.
func TestUnitPatternsRedactByShapeAfterTheValues(t *testing.T) {
	r := redactor()
	r.Pattern(regexp.MustCompile(`(user=)[a-z]+@[a-z.]+`), "${1}[email]")
	r.Pattern(regexp.MustCompile(`\[email\]`), "[address]")
	if got, want := r.Redact("user=ann@example.org account 123456789012"), "user=[address] account [account_id]"; got != want {
		t.Errorf("Redact = %q; want %q", got, want)
	}
	rendered, err := r.RedactJSON(map[string]string{"k": "user=ann@example.org"})
	if err != nil || !strings.Contains(rendered, "user=[address]") {
		t.Errorf("RedactJSON = %q, %v", rendered, err)
	}
	var out bytes.Buffer
	evidence.NewProgress(&out, r).Line("run", "user=ann@example.org")
	if !strings.Contains(out.String(), "user=[address]") {
		t.Errorf("the progress line %q", out.String())
	}
}

func TestUnitScrubErrorKeepsTheChain(t *testing.T) {
	r := redactor()
	cause := errors.New("cause")
	err := r.ScrubError(fmt.Errorf("account 123456789012 -----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----: %w", cause))
	if err.Error() != "account [account_id] [redacted private key]: cause" || !errors.Is(err, cause) {
		t.Errorf("ScrubError = %q", err)
	}
	if r.ScrubError(nil) != nil {
		t.Error("ScrubError(nil) is an error")
	}
}

// A failed apply's progress is timestamped lines whose source is padded to
// eight columns, a log group holding Terraform's error, and no account
// identifier.
func TestUnitProgressLinesAndGroups(t *testing.T) {
	var out bytes.Buffer
	p := evidence.NewProgress(&out, redactor())
	p.Line("profile", "workers-gcp: preflight passed; project iw-lab-project")
	p.Line("gcp", "cluster: apply (bound "+evidence.Duration(time.Hour)+")")
	p.Group("gcp cluster apply: Terraform log excerpt", []string{
		"Error: local-exec provisioner error in 987654321\n", "-----BEGIN PRIVATE KEY-----\nk\n-----END PRIVATE KEY-----",
	})
	text := out.String()
	if !regexp.MustCompile(`\[\+\d\d:\d\d:\d\d] profile  workers-gcp: preflight passed; project \[project_id\]`).MatchString(text) {
		t.Errorf("no preflight line:\n%s", text)
	}
	for _, want := range []string{
		"gcp      cluster: apply (bound 60m00s)\n",
		"::group::gcp cluster apply: Terraform log excerpt\nError: local-exec provisioner error in [project_number]\n" +
			"[redacted private key]\n::endgroup::\n",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("progress lacks %q:\n%s", want, text)
		}
	}
	for _, v := range []string{"iw-lab-project", "987654321"} {
		if strings.Contains(text, v) {
			t.Errorf("progress names %s", v)
		}
	}
}

func TestUnitAGroupScrubsAKeyBlockAcrossItsLines(t *testing.T) {
	var out bytes.Buffer
	evidence.NewProgress(&out, nil).Group("logs", []string{
		"before", "-----BEGIN EC PRIVATE KEY-----", "MHcCAQEEIIr", "-----END EC PRIVATE KEY-----", "after",
	})
	if want := "::group::logs\nbefore\n[redacted private key]\nafter\n::endgroup::\n"; out.String() != want {
		t.Errorf("group = %q, want %q", out.String(), want)
	}
}

func TestUnitDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		0: "0s", 59 * time.Second: "59s", time.Minute: "1m00s", 4*time.Minute + 5*time.Second: "4m05s", 2 * time.Hour: "120m00s",
	} {
		if got := evidence.Duration(d); got != want {
			t.Errorf("Duration(%v) = %s; want %s", d, got, want)
		}
	}
}

// Ports test_setup_inputs_name_only_private_files_for_the_secrets_they_create's
// read_private table entry and its other refusals.
func TestUnitReadPrivate(t *testing.T) {
	dir := t.TempDir()
	write := func(name, data string, perm os.FileMode) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(data), perm); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, perm); err != nil {
			t.Fatal(err)
		}
		return path
	}
	loose := write("loose.json", `{"id": "x", "secret": "y"}`, 0o644)
	if _, err := evidence.ReadPrivate(loose, "management"); !errors.Is(err, evidence.ErrNotPrivate) || !strings.Contains(err.Error(), "private") {
		t.Errorf("a loose file: %v", err)
	}
	refused := map[string]string{
		"missing":   filepath.Join(dir, "missing.json"),
		"directory": dir,
		"large":     write("large.json", `{"a": "`+strings.Repeat("x", evidence.PrivateFileLimit)+`"}`, 0o600),
		"not-json":  write("text.json", "secret", 0o600),
		"null":      write("null.json", "null", 0o600),
		"number":    write("number.json", `{"id": 1}`, 0o600),
		"empty":     write("empty.json", `{"id": ""}`, 0o600),
	}
	for name, path := range refused {
		if _, err := evidence.ReadPrivate(path, name); !errors.Is(err, evidence.ErrNotPrivate) || !strings.Contains(err.Error(), name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	private := write("private.json", `{"id": "x", "secret": "y"}`, 0o600)
	got, err := evidence.ReadPrivate(private, "management")
	if runtime.GOOS == "windows" {
		if err == nil {
			t.Error("Windows read a file without an owner-only mode")
		}
		return
	}
	if err != nil || got["id"] != "x" || got["secret"] != "y" {
		t.Errorf("ReadPrivate = %v, %v", got, err)
	}
}

// WritePrivate creates a file its owner alone reads, and keeps an existing
// file's mode, as write_json's opener does.
func TestUnitWritePrivate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "deployment.json")
	if err := evidence.WritePrivate(path, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := evidence.WritePrivate(path, []byte("two")); err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, path)
	if err != nil || string(raw) != "two" {
		t.Errorf("file holds %q, %v", raw, err)
	}
	if runtime.GOOS != "windows" && mode(t, path) != 0o600 {
		t.Errorf("mode %o; want 0600", mode(t, path))
	}
	if err := evidence.WritePrivate(filepath.Join(dir, "missing", "x"), nil); err == nil {
		t.Error("wrote below a missing directory")
	}
	if got, err := evidence.MarshalJSON(map[string]any{"b": []string{}, "a": "<&>"}); err != nil ||
		string(got) != "{\n  \"a\": \"<&>\",\n  \"b\": []\n}\n" {
		t.Errorf("MarshalJSON = %q, %v", got, err)
	}
}
