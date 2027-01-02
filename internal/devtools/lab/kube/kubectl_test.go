package kube_test

import (
	"context"
	"encoding/base64"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

func TestUnitKubectlRunsAgainstItsKubeconfig(t *testing.T) {
	f := &fake{answer: func(call) reply { return reply{stdout: "out", stderr: "err", code: 3} }}
	k := &kube.Kubectl{Kubeconfig: "/run/clouds/aws/setup/kubeconfig", Runner: f}
	out, err := k.Run(t.Context(), "get", "nodes")
	if err != nil {
		t.Fatal(err)
	}
	if *out != (kube.Output{Stdout: "out", Stderr: "err", Code: 3}) || !out.Failed() {
		t.Errorf("Run = %+v", out)
	}
	c := f.calls[0]
	if c.path != "kubectl" || c.kubeconfig != k.Kubeconfig || c.String() != "get nodes" || c.stdin != "" {
		t.Errorf("call = %+v", c)
	}
}

func TestUnitApplySendsTheDocumentOnStandardInputOnly(t *testing.T) {
	secret := "iwk_m4nagement-s3cr3t"
	document := map[string]any{
		"apiVersion": "v1", "kind": "Secret", "metadata": map[string]any{"name": "management"},
		"data": map[string]any{"secret": base64.StdEncoding.EncodeToString([]byte(secret))},
	}
	f := &fake{}
	k := &kube.Kubectl{Kubeconfig: "kubeconfig", Runner: f}
	if err := k.Apply(t.Context(), document, "Secret management"); err != nil {
		t.Fatal(err)
	}
	c := f.calls[0]
	if c.String() != "apply --server-side --field-manager=infraweave-lab -f -" {
		t.Errorf("args = %q", c.String())
	}
	if !strings.Contains(c.stdin, base64.StdEncoding.EncodeToString([]byte(secret))) || !strings.Contains(c.stdin, `"kind":"Secret"`) {
		t.Errorf("stdin = %q", c.stdin)
	}
}

func TestUnitARefusedApplyWithholdsKubectlsOutput(t *testing.T) {
	f := &fake{answer: func(call) reply {
		return reply{stderr: `Secret "management" is invalid: data.secret: aXdrX200bmFnZW1lbnQ=`, code: 1}
	}}
	k := &kube.Kubectl{Kubeconfig: "kubeconfig", Runner: f}
	err := k.Apply(t.Context(), map[string]string{"kind": "Secret"}, "Secret management")
	if !errors.Is(err, kube.ErrApply) || err.Error() != "kubectl refused to apply Secret management" {
		t.Errorf("Apply = %v", err)
	}
	if err := k.Apply(t.Context(), map[string]any{"bad": make(chan int)}, "the namespace"); err == nil {
		t.Error("Apply of a document that does not encode succeeded")
	}
	f.answer = func(call) reply { return reply{start: exec.ErrNotFound} }
	if err := k.Apply(t.Context(), map[string]string{}, "the namespace"); !errors.Is(err, kube.ErrUnavailable) {
		t.Errorf("Apply without kubectl = %v", err)
	}
}

func TestUnitAKubectlThatCannotAnswerIsUnavailable(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply reply
		bound time.Duration
		want  string
	}{
		{name: "not installed", reply: reply{start: exec.ErrNotFound}, want: "kubectl is not installed"},
		{name: "not executable", reply: reply{start: fs.ErrPermission}, want: "kubectl is not installed"},
		{name: "past its bound", reply: reply{hang: true}, want: "kubectl did not answer within 60 seconds"},
		{
			name: "past a short bound", reply: reply{hang: true}, bound: 500 * time.Millisecond,
			want: "kubectl did not answer within 0.5 seconds",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				k := &kube.Kubectl{Kubeconfig: "kubeconfig", Runner: &fake{answer: func(call) reply { return tc.reply }}}
				var err error
				if tc.bound > 0 {
					_, err = k.RunWithin(t.Context(), tc.bound, "get", "nodes")
				} else {
					_, err = k.Run(t.Context(), "get", "nodes")
				}
				var unavailable *kube.UnavailableError
				if !errors.As(err, &unavailable) || !errors.Is(err, kube.ErrUnavailable) || err.Error() != tc.want {
					t.Errorf("Run = %v, want %q", err, tc.want)
				}
			})
		})
	}
}

func TestUnitAMissingKubectlExecutableIsUnavailable(t *testing.T) {
	k := &kube.Kubectl{Kubeconfig: "kubeconfig", Path: filepath.Join(t.TempDir(), "kubectl")}
	if _, err := k.Run(t.Context(), "version"); !errors.Is(err, kube.ErrUnavailable) {
		t.Errorf("Run = %v", err)
	}
}

func TestUnitACancelledKubectlIsNotUnavailable(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	k := &kube.Kubectl{Kubeconfig: "kubeconfig", Runner: &fake{}}
	if _, err := k.Run(ctx, "get", "nodes"); !errors.Is(err, context.Canceled) || errors.Is(err, kube.ErrUnavailable) {
		t.Errorf("Run = %v", err)
	}
}

func TestUnitWriteKubeconfigTrustsTheStageCAAndStoresNoToken(t *testing.T) {
	cluster := kube.Cluster{
		Endpoint:      "https://run-workers.example.test",
		CACertificate: "-----BEGIN CERTIFICATE-----\nMIIBlab\n-----END CERTIFICATE-----\n",
	}
	for _, tc := range []struct {
		golden string
		cred   kube.Credential
	}{
		{testdata + "/kubeconfig-aws.json", kube.Credential{Command: "aws", Args: []string{
			"eks", "get-token", "--cluster-name", "run-workers", "--region", "eu-west-1", "--output", "json",
		}}},
		{testdata + "/kubeconfig-gcp.json", kube.Credential{Command: "gke-gcloud-auth-plugin", ProvideClusterInfo: true}},
	} {
		t.Run(filepath.Base(tc.golden), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "kubeconfig")
			if err := kube.WriteKubeconfig(path, cluster, tc.cred); err != nil {
				t.Fatal(err)
			}
			got, err := repofiles.Read(t, path)
			if err != nil {
				t.Fatal(err)
			}
			want, err := repofiles.Read(t, tc.golden)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != string(want) {
				t.Errorf("kubeconfig =\n%s\nwant\n%s", got, want)
			}
			assertPrivate(t, path)
		})
	}
	if err := kube.WriteKubeconfig(filepath.Join(t.TempDir(), "missing", "kubeconfig"), cluster, kube.Credential{}); err == nil {
		t.Error("WriteKubeconfig into a missing directory succeeded")
	}
}

// assertPrivate fails unless path is readable by its owner alone. Windows
// reports no owner-only mode.
func assertPrivate(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 && os.PathSeparator == '/' {
		t.Errorf("%s mode = %o, want 600", filepath.Base(path), mode)
	}
}
