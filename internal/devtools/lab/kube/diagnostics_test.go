package kube_test

import (
	"bytes"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const account = "123456789012"

// testdata is this package's testdata directory, relative to the module
// root as repofiles reads it.
const testdata = "internal/devtools/lab/kube/testdata"

// state is a cluster's answers to kubectl: the first rule whose every
// match occurs in a call's joined arguments answers it, and a call no
// rule matches prints nothing. Unavailable is "missing" for a kubectl
// that is not installed and "timeout" for one that never answers.
type state struct {
	Rules []struct {
		Match       []string `json:"match"`
		Stdout      string   `json:"stdout"`
		Stderr      string   `json:"stderr"`
		Exit        int      `json:"exit"`
		Unavailable string   `json:"unavailable"`
	} `json:"rules"`
}

func (s *state) answer(c call) reply {
	joined := c.String()
	for _, r := range s.Rules {
		matched := true
		for _, m := range r.Match {
			matched = matched && strings.Contains(joined, m)
		}
		if !matched {
			continue
		}
		switch r.Unavailable {
		case "missing":
			return reply{start: exec.ErrNotFound}
		case "timeout":
			return reply{hang: true}
		}
		return reply{stdout: r.Stdout, stderr: r.Stderr, code: r.Exit}
	}
	return reply{}
}

func golden(t *testing.T, name string) string {
	t.Helper()
	raw, err := repofiles.Read(t, filepath.Join(testdata, "diagnostics", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// diagnosed runs Diagnose against the recorded cluster state and returns
// the run directory, the evidence file's name, what was printed and the
// fake's calls.
func diagnosed(t *testing.T, progress bool) (string, string, string, []string) {
	t.Helper()
	var s state
	if err := json.Unmarshal([]byte(golden(t, "state.json")), &s); err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	config := filepath.Join(directory, "kubeconfig")
	if err := evidence.WritePrivate(config, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	f := &fake{answer: s.answer}
	r := &evidence.Redactor{}
	r.Identifiers(map[string]string{"account_id": account})
	var printed bytes.Buffer
	var name string
	synctest.Test(t, func(t *testing.T) {
		d := kube.Diagnosis{Directory: directory, Where: "aws", Phase: "cleanup", Namespace: "iw-workers", Redactor: r}
		if progress {
			d.Progress = evidence.NewProgress(&printed, r)
		}
		var err error
		name, err = (&kube.Kubectl{Kubeconfig: config, Runner: f}).Diagnose(t.Context(), d)
		if err != nil {
			t.Fatal(err)
		}
	})
	return directory, name, printed.String(), f.lines()
}

func TestUnitDiagnosticsMatchTheRecordedEvidenceAndSummary(t *testing.T) {
	directory, name, printed, calls := diagnosed(t, true)
	if name != "aws-kubernetes-cleanup.log" {
		t.Fatalf("name = %q", name)
	}
	path := filepath.Join(directory, evidence.Directory, name)
	file, err := repofiles.Read(t, path)
	if err != nil {
		t.Fatal(err)
	}
	if want := golden(t, "evidence.log"); string(file) != want {
		t.Errorf("evidence =\n%s\nwant\n%s", file, want)
	}
	assertPrivate(t, path)
	progress, summary, _ := strings.Cut(printed, "\n")
	if want := golden(t, "progress.txt"); regexp.MustCompile(`^\[\+\d\d:\d\d:\d\d\] `).ReplaceAllString(progress, "")+"\n" != want {
		t.Errorf("progress line = %q, want %q", progress, want)
	}
	if want := golden(t, "summary.txt"); summary != want {
		t.Errorf("summary =\n%s\nwant\n%s", summary, want)
	}
	if want := golden(t, "calls.txt"); strings.Join(calls, "\n")+"\n" != want {
		t.Errorf("calls =\n%s\nwant\n%s", strings.Join(calls, "\n"), want)
	}
}

func TestUnitDiagnosticsNeverPublishAnAccountOrReadASecret(t *testing.T) {
	directory, name, printed, calls := diagnosed(t, true)
	file, err := repofiles.Read(t, filepath.Join(directory, evidence.Directory, name))
	if err != nil {
		t.Fatal(err)
	}
	for what, text := range map[string]string{"evidence": string(file), "summary": printed} {
		if strings.Contains(text, account) || !strings.Contains(text, "[account_id]") {
			t.Errorf("%s does not redact the account", what)
		}
	}
	for _, c := range calls {
		if strings.Contains(c, "secrets,") || strings.Contains(c, ",secrets") {
			t.Errorf("a call reads secrets with other kinds: %q", c)
		}
		if strings.HasPrefix(c, "get secrets") && !regexp.MustCompile(`-o (name|custom-columns=)`).MatchString(c) {
			t.Errorf("a call reads secret values: %q", c)
		}
	}
}

func TestUnitDiagnosticsWithoutProgressStillPublishTheEvidence(t *testing.T) {
	directory, name, printed, _ := diagnosed(t, false)
	file, err := repofiles.Read(t, filepath.Join(directory, evidence.Directory, name))
	if err != nil {
		t.Fatal(err)
	}
	if string(file) != golden(t, "evidence.log") || printed != "" {
		t.Errorf("evidence matches: %t, printed %q", string(file) == golden(t, "evidence.log"), printed)
	}
}

func TestUnitAClusterNeverReachedHasNoDiagnostics(t *testing.T) {
	f := &fake{}
	k := &kube.Kubectl{Kubeconfig: filepath.Join(t.TempDir(), "kubeconfig"), Runner: f}
	name, err := k.Diagnose(t.Context(), kube.Diagnosis{Directory: t.TempDir(), Where: "aws", Phase: "cleanup"})
	if name != "" || err != nil || len(f.calls) != 0 {
		t.Errorf("Diagnose = %q, %v after %d calls", name, err, len(f.calls))
	}
}

func TestUnitAnUnreadableClusterIsRecordedAsSuch(t *testing.T) {
	directory := t.TempDir()
	config := filepath.Join(directory, "kubeconfig")
	if err := evidence.WritePrivate(config, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	f := &fake{answer: func(call) reply { return reply{stderr: "Unable to connect to the server\n", code: 1} }}
	var printed bytes.Buffer
	name, err := (&kube.Kubectl{Kubeconfig: config, Runner: f}).Diagnose(t.Context(), kube.Diagnosis{
		Directory: directory, Where: "kubernetes", Phase: "provision", Namespace: "owned",
		Progress: evidence.NewProgress(&printed, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	file, err := repofiles.Read(t, filepath.Join(directory, evidence.Directory, name))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(file), "==== nodes (exit 1)\nUnable to connect to the server\n\n") {
		t.Errorf("evidence = %q", file)
	}
	want := "-- workloads\n(could not be read)\n-- worker pools and workers\n(could not be read)\n" +
		"-- latest events\n(could not be read)\n-- worker pool conditions\n(could not be read)\n::endgroup::\n"
	if !strings.HasSuffix(printed.String(), want) {
		t.Errorf("summary = %q", printed.String())
	}
	if n := len(f.calls); n != 12 {
		t.Errorf("%d calls, want 12 reads without Pods or kinds", n)
	}
}

func TestUnitDiagnosticsThatCannotBePublishedFail(t *testing.T) {
	directory := t.TempDir()
	config := filepath.Join(directory, "kubeconfig")
	if err := evidence.WritePrivate(config, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	if err := journal.WriteJSON(filepath.Join(directory, evidence.Directory), "a file"); err != nil {
		t.Fatal(err)
	}
	_, err := (&kube.Kubectl{Kubeconfig: config, Runner: &fake{}}).Diagnose(t.Context(),
		kube.Diagnosis{Directory: directory, Where: "aws", Phase: "cleanup", Namespace: "iw-workers"})
	if err == nil || !strings.Contains(err.Error(), "kubernetes diagnostics") {
		t.Errorf("Diagnose = %v", err)
	}
}

func TestUnitLatestEventsKeepTheirHeader(t *testing.T) {
	directory := t.TempDir()
	config := filepath.Join(directory, "kubeconfig")
	if err := evidence.WritePrivate(config, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	f := &fake{answer: func(c call) reply {
		if strings.HasPrefix(c.String(), "get events") {
			return reply{stdout: "LAST SEEN\r\n1m BackOff\r2m Pulled\x0b3m Killing"}
		}
		return reply{}
	}}
	var printed bytes.Buffer
	if _, err := (&kube.Kubectl{Kubeconfig: config, Runner: f}).Diagnose(t.Context(), kube.Diagnosis{
		Directory: directory, Where: "aws", Phase: "cleanup", Namespace: "iw-workers",
		Progress: evidence.NewProgress(&printed, nil),
	}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(printed.String(), "-- latest events\nLAST SEEN\n1m BackOff\n2m Pulled\n3m Killing\n-- worker pool") {
		t.Errorf("summary = %q", printed.String())
	}
}

func TestUnitDiagnosticsPublishNoPrivateKeyBlock(t *testing.T) {
	directory := t.TempDir()
	config := filepath.Join(directory, "kubeconfig")
	if err := evidence.WritePrivate(config, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	block := "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEAlab\nc2VjcmV0LWtleS1ib2R5\n-----END RSA PRIVATE KEY-----"
	f := &fake{answer: func(c call) reply {
		switch args := c.String(); {
		case strings.HasPrefix(args, "get pods"):
			return reply{stdout: "pod/controller-0\n"}
		case strings.HasPrefix(args, "logs pod/controller-0") && !strings.Contains(args, "--previous"):
			return reply{stdout: "started\n" + block + "\nready\n"}
		case strings.HasPrefix(args, "get events"):
			return reply{stderr: "bad key " + block, code: 1}
		}
		return reply{}
	}}
	var printed bytes.Buffer
	name, err := (&kube.Kubectl{Kubeconfig: config, Runner: f}).Diagnose(t.Context(), kube.Diagnosis{
		Directory: directory, Where: "aws", Phase: "cleanup", Namespace: "iw-workers",
		Progress: evidence.NewProgress(&printed, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	file, err := repofiles.Read(t, filepath.Join(directory, evidence.Directory, name))
	if err != nil {
		t.Fatal(err)
	}
	for what, text := range map[string]string{"evidence": string(file), "summary": printed.String()} {
		for _, part := range []string{"PRIVATE KEY-----", "MIIEowIBAAKCAQEAlab", "c2VjcmV0LWtleS1ib2R5"} {
			if strings.Contains(text, part) {
				t.Errorf("%s holds %q:\n%s", what, part, text)
			}
		}
		if !strings.Contains(text, evidence.PrivateKeyMarker) {
			t.Errorf("%s does not mark the removed key", what)
		}
	}
}
