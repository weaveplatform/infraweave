package kube_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
)

const ownedSecretMetadata = `[{"name":"controller","namespace":"lab","uid":"secret-uid","resourceVersion":"71","labels":{"io.infraweave.lab.owner":"iw-lab-owner"}}]`

func TestUnitOwnedDeleteUsesObservedPreconditions(t *testing.T) {
	t.Parallel()
	seen := false
	f := &fake{answer: func(c call) reply {
		switch c.String() {
		case "get secret controller --namespace lab --ignore-not-found -o jsonpath-as-json={.metadata}":
			if seen {
				return reply{}
			}
			return reply{stdout: ownedSecretMetadata}
		case "delete --raw /api/v1/namespaces/lab/secrets/controller -f -":
			var options struct {
				Preconditions map[string]string `json:"preconditions"`
			}
			if err := json.Unmarshal([]byte(c.stdin), &options); err != nil ||
				options.Preconditions["uid"] != "secret-uid" || options.Preconditions["resourceVersion"] != "71" {
				t.Fatalf("delete did not use the read identity: %s, %v", c.stdin, err)
			}
			seen = true
			return reply{}
		default:
			t.Fatalf("unexpected kubectl request %q", c.String())
			return reply{}
		}
	}}
	k := kube.Kubectl{Runner: f}
	err := k.DeleteOwned(t.Context(), kube.Object{Namespace: "lab", Name: "controller"}, "iw-lab-owner", "secret-uid", time.Minute)
	if err != nil || !seen || len(f.calls) != 3 {
		t.Fatalf("DeleteOwned = %v, calls = %v", err, f.lines())
	}
}

func TestUnitOwnedDeleteRefusesForeignAndReplacedSecrets(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, before string }{
		{"foreign owner", strings.Replace(ownedSecretMetadata, "iw-lab-owner", "iw-lab-other", 1)},
		{"replaced UID", strings.Replace(ownedSecretMetadata, "secret-uid", "replacement", 1)},
		{"malformed", `[{}]`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := &fake{answer: func(call) reply { return reply{stdout: tc.before} }}
			k := kube.Kubectl{Runner: f}
			err := k.DeleteOwned(t.Context(), kube.Object{Namespace: "lab", Name: "controller"}, "iw-lab-owner", "secret-uid", time.Minute)
			if !errors.Is(err, kube.ErrOwnership) || len(f.calls) != 1 {
				t.Fatalf("refusal was %v, calls = %v", err, f.lines())
			}
		})
	}
}

func TestUnitCreateDoesNotOverwriteOrExposeASecret(t *testing.T) {
	t.Parallel()
	const secret = "private-value-fixture"
	f := &fake{answer: func(c call) reply {
		if !strings.HasPrefix(c.String(), "create ") || strings.Contains(c.String(), secret) || !strings.Contains(c.stdin, secret) {
			t.Fatalf("create used an unsafe kubectl request")
		}
		return reply{stderr: "AlreadyExists: " + secret, code: 1}
	}}
	k := kube.Kubectl{Runner: f}
	_, err := k.Create(t.Context(), kube.Object{Namespace: "lab", Name: "controller"}, map[string]string{"value": secret})
	if !errors.Is(err, kube.ErrOwnership) || strings.Contains(err.Error(), secret) {
		t.Fatalf("expected a redacted create refusal, got %v", err)
	}
}

func TestUnitWaitAPIRequiresAuthenticatedReadiness(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var checked int
		f := &fake{answer: func(c call) reply {
			if c.String() != "get --raw /readyz" {
				t.Fatalf("unexpected readiness command: %q", c.String())
			}
			checked++
			if checked == 1 {
				return reply{code: 1, stderr: "service temporarily unavailable"}
			}
			return reply{stdout: "ok"}
		}}
		k := kube.Kubectl{Runner: f}
		if err := k.WaitAPI(t.Context(), time.Minute); err != nil || checked != 2 {
			t.Fatalf("readiness = %v, checks = %d", err, checked)
		}
	})
}
