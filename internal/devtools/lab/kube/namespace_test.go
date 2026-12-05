package kube_test

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
)

const finalizer = "Some content in the namespace has finalizers remaining: workers.infraweave.io/pool in 1 resource instances"

// cluster answers a namespace deletion: delete answers the delete, present
// whether the namespace still lists, and conditions its status messages.
type cluster struct {
	delete     reply
	present    func(time.Duration) reply
	conditions reply
	started    time.Time
}

func (c *cluster) answer(call call) reply {
	switch args := call.String(); {
	case strings.HasPrefix(args, "delete namespace"):
		return c.delete
	case strings.Contains(args, "jsonpath="):
		return c.conditions
	default:
		return c.present(time.Since(c.started))
	}
}

func held(time.Duration) reply { return reply{stdout: "namespace/iw-workers\n"} }

// deleting runs DeleteNamespace with bound against c in a bubble and
// returns its progress lines without their timestamps and its error.
func deleting(t *testing.T, c *cluster, bound time.Duration) ([]string, error) {
	t.Helper()
	var err error
	var printed bytes.Buffer
	synctest.Test(t, func(t *testing.T) {
		c.started = time.Now()
		k := &kube.Kubectl{Kubeconfig: "kubeconfig", Runner: &fake{answer: c.answer}}
		err = k.DeleteNamespace(t.Context(), kube.NamespaceDeletion{
			Where: "azure", Namespace: "iw-workers", Bound: bound, Progress: evidence.NewProgress(&printed, nil),
		})
	})
	text := regexp.MustCompile(`(?m)^\[\+\d\d:\d\d:\d\d\] `).ReplaceAllString(printed.String(), "")
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n"), err
}

func TestUnitATerminatingNamespaceReportsWhatHoldsItUntilItGoes(t *testing.T) {
	lines, err := deleting(t, &cluster{
		present: func(elapsed time.Duration) reply {
			if elapsed < 65*time.Second {
				return held(elapsed)
			}
			return reply{}
		},
		conditions: reply{stdout: finalizer + "; "},
	}, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"azure    setup: namespace iw-workers still terminating after 1m00s: " + finalizer,
		"azure    setup: namespace iw-workers deleted in 1m05s",
	}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("lines =\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

func TestUnitANamespaceHeldPastTheBoundNamesItsFinalizer(t *testing.T) {
	lines, err := deleting(t, &cluster{present: held, conditions: reply{stdout: finalizer + "; "}}, 10*time.Minute)
	want := "azure setup namespace iw-workers could not be deleted within 10m00s: " + finalizer
	if !errors.Is(err, kube.ErrNamespaceRemains) || err.Error() != want {
		t.Fatalf("DeleteNamespace = %v, want %q", err, want)
	}
	if len(lines) != 10 {
		t.Fatalf("%d lines, want one a minute and the failure:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	for i, l := range lines[:9] {
		if w := "azure    setup: namespace iw-workers still terminating after " + evidence.Duration(time.Duration(i+1)*time.Minute) +
			": " + finalizer; l != w {
			t.Errorf("line %d = %q, want %q", i, l, w)
		}
	}
	if w := "azure    setup: namespace iw-workers could not be deleted: " + finalizer; lines[9] != w {
		t.Errorf("last line = %q, want %q", lines[9], w)
	}
}

func TestUnitANamespaceThatCannotBeReadIsNeverTakenAsGone(t *testing.T) {
	lines, err := deleting(t, &cluster{
		present:    func(time.Duration) reply { return reply{stderr: "Unable to connect to the server", code: 1} },
		conditions: reply{code: 1},
	}, 2*time.Minute)
	if !errors.Is(err, kube.ErrNamespaceRemains) ||
		err.Error() != "azure setup namespace iw-workers could not be deleted within 2m00s: its status could not be read" {
		t.Fatalf("DeleteNamespace = %v", err)
	}
	for _, l := range lines {
		if strings.Contains(l, "deleted in") {
			t.Errorf("an unreadable namespace was reported deleted: %q", l)
		}
	}
}

func TestUnitARefusedDeletionNamesTheBlockers(t *testing.T) {
	_, err := deleting(t, &cluster{
		delete:     reply{stderr: "timed out waiting for the condition", code: 1},
		conditions: reply{stdout: "Some content in the namespace has finalizers remaining: workers.infraweave.io/release in 1 resource instances; "},
	}, 10*time.Minute)
	want := "azure setup namespace iw-workers could not be deleted: " +
		"Some content in the namespace has finalizers remaining: workers.infraweave.io/release in 1 resource instances"
	if !errors.Is(err, kube.ErrNamespaceRemains) || err.Error() != want {
		t.Errorf("DeleteNamespace = %v, want %q", err, want)
	}
}

func TestUnitAnUnavailableKubectlStopsTheDeletion(t *testing.T) {
	for _, tc := range []struct {
		name    string
		cluster *cluster
	}{
		{"at the delete", &cluster{delete: reply{start: exec.ErrNotFound}}},
		{"while waiting", &cluster{present: func(time.Duration) reply { return reply{hang: true} }}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := deleting(t, tc.cluster, 10*time.Minute); !errors.Is(err, kube.ErrUnavailable) {
				t.Errorf("DeleteNamespace = %v", err)
			}
		})
	}
}

func TestUnitACancelledDeletionStopsWaiting(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		k := &kube.Kubectl{Kubeconfig: "kubeconfig", Runner: &fake{answer: func(c call) reply {
			if strings.HasPrefix(c.String(), "get namespace") {
				cancel()
				return held(0)
			}
			return reply{}
		}}}
		err := k.DeleteNamespace(ctx, kube.NamespaceDeletion{Where: "azure", Namespace: "iw-workers", Bound: time.Hour})
		if !errors.Is(err, context.Canceled) {
			t.Errorf("DeleteNamespace = %v", err)
		}
	})
}

func TestUnitNamespaceBlockers(t *testing.T) {
	for _, tc := range []struct {
		name  string
		reply reply
		want  string
	}{
		{"conditions", reply{stdout: "first; second; "}, "first; second"},
		{"none reported", reply{stdout: " "}, "no blocking condition is reported"},
		{"unreadable", reply{code: 1}, "its status could not be read"},
		{"no kubectl", reply{start: exec.ErrNotFound}, "kubectl is not installed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fake{answer: func(call) reply { return tc.reply }}
			k := &kube.Kubectl{Kubeconfig: "kubeconfig", Runner: f}
			if got := k.NamespaceBlockers(t.Context(), "iw-workers"); got != tc.want {
				t.Errorf("NamespaceBlockers = %q, want %q", got, tc.want)
			}
			want := `get namespace iw-workers -o jsonpath={range .status.conditions[?(@.status=="True")]}{.message}{'; '}{end}`
			if f.calls[0].String() != want {
				t.Errorf("call = %q", f.calls[0].String())
			}
		})
	}
}
