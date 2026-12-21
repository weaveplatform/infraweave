package kube_test

import (
	"bytes"
	"errors"
	"regexp"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
)

const poolSelector = "cloud.google.com/gke-nodepool=workers"

const (
	noNode       = `{"items":[]}`
	joiningNode  = `{"items":[{"metadata":{"name":"gke-a"},"status":{"conditions":[{"type":"Ready","status":"False"}]}}]}`
	readyNodeDoc = `{"items":[{"metadata":{"name":"gke-a"},"status":{"conditions":[{"type":"Ready","status":"True"}]}}]}`
)

// waiting runs WaitForReadyNode with bound against nodes, which answers
// each node listing by the time since the wait started, in a bubble, and
// returns its progress lines without their timestamps, the time it took,
// the calls it made and its error.
func waiting(t *testing.T, nodes func(time.Duration) reply, bound time.Duration) ([]string, time.Duration, []string, error) {
	t.Helper()
	var err error
	var took time.Duration
	var printed bytes.Buffer
	f := &fake{}
	synctest.Test(t, func(t *testing.T) {
		started := time.Now()
		f.answer = func(call) reply { return nodes(time.Since(started)) }
		k := &kube.Kubectl{Kubeconfig: "kubeconfig", Runner: f}
		err = k.WaitForReadyNode(t.Context(), kube.NodeWait{
			Where: "gcp", Selector: poolSelector, Bound: bound, Progress: evidence.NewProgress(&printed, nil),
		})
		took = time.Since(started)
	})
	text := regexp.MustCompile(`(?m)^\[\+\d\d:\d\d:\d\d\] `).ReplaceAllString(printed.String(), "")
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n"), took, f.lines(), err
}

// A node pool whose autoscaler adds its first node after the pool's
// create returned is waited for until the node is Ready.
func TestUnitTheWaitEndsWhenAPoolNodeIsReady(t *testing.T) {
	lines, took, calls, err := waiting(t, func(elapsed time.Duration) reply {
		switch {
		case elapsed < 30*time.Second:
			return reply{stdout: noNode}
		case elapsed < 50*time.Second:
			return reply{stdout: joiningNode}
		}
		return reply{stdout: readyNodeDoc}
	}, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if took != 50*time.Second {
		t.Errorf("the wait took %s, want the 50s until the node was Ready", took)
	}
	if want := "get nodes -l " + poolSelector + " -o json"; calls[0] != want {
		t.Errorf("the first call = %q, want %q", calls[0], want)
	}
	if want := "gcp      node pool: node gke-a Ready after 50s"; lines[len(lines)-1] != want {
		t.Errorf("lines = %q, want the last %q", lines, want)
	}
}

func TestUnitAPoolThatNeverGetsANodeFailsAtTheBound(t *testing.T) {
	lines, took, _, err := waiting(t, func(time.Duration) reply { return reply{stdout: noNode} }, 10*time.Minute)
	if !errors.Is(err, kube.ErrNoReadyNode) {
		t.Fatalf("WaitForReadyNode = %v, want ErrNoReadyNode", err)
	}
	if want := "gcp has no Ready node labelled " + poolSelector + " within 10m00s: no node carries the label"; err.Error() != want {
		t.Errorf("error = %q, want %q", err, want)
	}
	if took != 10*time.Minute {
		t.Errorf("the wait took %s, want its bound", took)
	}
	if !strings.Contains(strings.Join(lines, "\n"), "gcp      node pool: no Ready node labelled "+poolSelector+" after 1m00s: no node carries the label") {
		t.Errorf("the wait reported nothing while it waited: %q", lines)
	}
}

func TestUnitANodeListingThatFailsIsAskedAgainAndNamedAtTheBound(t *testing.T) {
	_, _, _, err := waiting(t, func(elapsed time.Duration) reply {
		if elapsed < time.Minute {
			return reply{code: 1, stderr: "Unable to connect to the server"}
		}
		return reply{stdout: "not json"}
	}, 2*time.Minute)
	if !errors.Is(err, kube.ErrNoReadyNode) || !strings.HasSuffix(err.Error(), "the node listing is not JSON") {
		t.Errorf("WaitForReadyNode = %v, want ErrNoReadyNode naming the last answer", err)
	}
	_, _, _, err = waiting(t, func(time.Duration) reply { return reply{code: 1} }, time.Minute)
	if !errors.Is(err, kube.ErrNoReadyNode) || !strings.HasSuffix(err.Error(), "kubectl get nodes exited 1") {
		t.Errorf("WaitForReadyNode = %v, want ErrNoReadyNode naming the failed listing", err)
	}
}

func TestUnitAnUnavailableKubectlEndsTheWait(t *testing.T) {
	_, _, _, err := waiting(t, func(time.Duration) reply { return reply{start: errors.New("exec: not found")} }, time.Minute)
	if err == nil || errors.Is(err, kube.ErrNoReadyNode) {
		t.Errorf("WaitForReadyNode = %v, want kubectl's own failure", err)
	}
}
