package kube_test

import (
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
)

const heldPool = `{"items":[{"metadata":{"name":"stable"},"status":{"conditions":[` +
	`{"type":"Bound","reason":"Bound","message":"bound"},` +
	`{"type":"Terminating","reason":"RemoteUnavailable","message":"unreachable."}]}}]}`

func TestUnitWorkerPoolsReadTheirTerminatingCondition(t *testing.T) {
	k := &kube.Kubectl{Runner: &fake{answer: func(call) reply { return reply{stdout: heldPool} }}}
	pools, err := k.WorkerPools(t.Context(), "iw-workers")
	if err != nil || len(pools) != 1 || pools[0] != (kube.HeldPool{Name: "stable", Terminating: "RemoteUnavailable: unreachable."}) {
		t.Fatalf("pools %+v, %v", pools, err)
	}
	for name, r := range map[string]reply{
		"no resource type": {code: 1, stderr: `error: the server doesn't have a resource type "workerpools"`},
		"empty":            {},
	} {
		k := &kube.Kubectl{Runner: &fake{answer: func(call) reply { return r }}}
		if pools, err := k.WorkerPools(t.Context(), "iw-workers"); err != nil || len(pools) != 0 {
			t.Errorf("%s: pools %+v, %v", name, pools, err)
		}
	}
	for name, r := range map[string]reply{
		"refused":  {code: 1, stderr: "forbidden"},
		"not JSON": {stdout: "{"},
	} {
		k := &kube.Kubectl{Runner: &fake{answer: func(call) reply { return r }}}
		if _, err := k.WorkerPools(t.Context(), "iw-workers"); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	gone := &kube.Kubectl{Runner: &fake{answer: func(call) reply { return reply{start: exec.ErrNotFound} }}}
	if _, err := gone.WorkerPools(t.Context(), "iw-workers"); !errors.Is(err, kube.ErrUnavailable) {
		t.Errorf("an absent kubectl: %v", err)
	}
}

func TestUnitHelmReleasesAreNamedOnce(t *testing.T) {
	k := &kube.Kubectl{Runner: &fake{answer: func(call) reply {
		return reply{stdout: "secret/sh.helm.release.v1.workers.v1\nsecret/sh.helm.release.v1.workers.v2\n\nsecret/other\nsecret/sh.helm.release.v1.other.v1\n"}
	}}}
	if names, err := k.HelmReleases(t.Context(), "iw-workers"); err != nil || !slices.Equal(names, []string{"workers", "other"}) {
		t.Fatalf("releases %v, %v", names, err)
	}
	refused := &kube.Kubectl{Runner: &fake{answer: func(call) reply { return reply{code: 1} }}}
	if _, err := refused.HelmReleases(t.Context(), "iw-workers"); !errors.Is(err, kube.ErrWorkerPools) {
		t.Errorf("a refused read: %v", err)
	}
}

func TestUnitReleasingPoolsReportsThoseItCouldNotDelete(t *testing.T) {
	none := &kube.Kubectl{Runner: &fake{}}
	if held, err := none.ReleasePools(t.Context(), kube.PoolRelease{Namespace: "iw-workers", Bound: time.Minute}); err != nil || held != nil {
		t.Errorf("no pools: %v, %v", held, err)
	}
	refused := &kube.Kubectl{Runner: &fake{answer: func(c call) reply {
		if strings.HasPrefix(c.String(), "delete") {
			return reply{code: 1}
		}
		return reply{stdout: heldPool}
	}}}
	if _, err := refused.ReleasePools(t.Context(), kube.PoolRelease{Namespace: "iw-workers", Bound: time.Minute}); !errors.Is(err, kube.ErrWorkerPools) {
		t.Errorf("a refused delete: %v", err)
	}
	synctest.Test(t, func(t *testing.T) {
		k := &kube.Kubectl{Runner: &fake{answer: func(call) reply { return reply{stdout: heldPool} }}}
		held, err := k.ReleasePools(t.Context(), kube.PoolRelease{Namespace: "iw-workers", Bound: 2 * time.Minute})
		if err != nil || len(held) != 1 || held[0].Name != "stable" {
			t.Errorf("held %+v, %v", held, err)
		}
	})
}

func TestUnitRemovingTheCleanupFinalizerKeepsTheOthersUnderATest(t *testing.T) {
	f := &fake{answer: func(c call) reply {
		if strings.HasPrefix(c.String(), "get") {
			return reply{stdout: `["other","workers.infraweave.io/cleanup"]`}
		}
		return reply{}
	}}
	k := &kube.Kubectl{Runner: f}
	if err := k.RemoveCleanupFinalizer(t.Context(), "iw-workers", "stable"); err != nil {
		t.Fatal(err)
	}
	lines := f.lines()
	want := `patch workerpools.workers.infraweave.io stable --namespace iw-workers --type=json -p ` +
		`[{"op":"test","path":"/metadata/finalizers","value":["other","workers.infraweave.io/cleanup"]},` +
		`{"op":"replace","path":"/metadata/finalizers","value":["other"]}]`
	if len(lines) != 2 || lines[1] != want {
		t.Fatalf("kubectl ran %q", lines)
	}
	for name, answer := range map[string]func(call) reply{
		"a refused read": func(call) reply { return reply{code: 1} },
		"unreadable":     func(call) reply { return reply{stdout: "["} },
		"a refused patch": func(c call) reply {
			return reply{stdout: `["` + kube.CleanupFinalizer + `"]`, code: map[bool]int{true: 1}[strings.HasPrefix(c.String(), "patch")]}
		},
	} {
		k := &kube.Kubectl{Runner: &fake{answer: answer}}
		if err := k.RemoveCleanupFinalizer(t.Context(), "iw-workers", "stable"); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	for name, out := range map[string]string{"gone": "", "released": `["other"]`} {
		f := &fake{answer: func(call) reply { return reply{stdout: out} }}
		k := &kube.Kubectl{Runner: f}
		if err := k.RemoveCleanupFinalizer(t.Context(), "iw-workers", "stable"); err != nil || len(f.lines()) != 1 {
			t.Errorf("%s: %v after %q", name, err, f.lines())
		}
	}
}
