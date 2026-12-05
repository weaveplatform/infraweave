package kube_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/kube"
	"github.com/weaveplatform/infraweave/test/lab/evidence"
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

func TestUnitOwnedNamespaceDeletionReportsBlockersWithinItsBound(t *testing.T) {
	for _, tc := range []struct {
		name       string
		disappears bool
	}{
		{name: "eventual absence", disappears: true},
		{name: "held past the bound"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				started := time.Now()
				var printed bytes.Buffer
				redactor := &evidence.Redactor{}
				redactor.Secret("fixture-private", "[private]")
				deleted := false
				f := &fake{answer: func(c call) reply {
					switch req := c.String(); {
					case req == "get namespace lab --ignore-not-found -o jsonpath-as-json={.metadata}":
						if tc.disappears && deleted && time.Since(started) >= 65*time.Second {
							return reply{}
						}
						return reply{stdout: `[{"name":"lab","uid":"namespace-uid","resourceVersion":"42","labels":{"io.infraweave.lab.owner":"iw-lab-owner"}}]`}
					case req == "delete --raw /api/v1/namespaces/lab -f -":
						if deleted || !strings.Contains(c.stdin, `"resourceVersion":"42"`) || !strings.Contains(c.stdin, `"uid":"namespace-uid"`) {
							t.Fatalf("delete omitted the version or UID: %s", c.stdin)
						}
						deleted = true
						return reply{}
					case strings.Contains(req, ".status.conditions"):
						return reply{stdout: "finalizers remaining on fixture-private"}
					default:
						t.Fatalf("unexpected kubectl request %q", req)
						return reply{}
					}
				}}
				k := &kube.Kubectl{Runner: f}
				const bound = 66 * time.Second
				err := k.DeleteOwnedNamespace(t.Context(), kube.NamespaceDeletion{
					Where: "azure", Namespace: "lab", Bound: bound,
					Progress: evidence.NewProgress(&printed, nil), Redactor: redactor,
				}, "iw-lab-owner", "namespace-uid")
				progress := printed.String()
				if !deleted || !strings.Contains(progress, "still terminating after 1m00s: finalizers remaining on [private]") ||
					strings.Contains(progress, "fixture-private") {
					t.Fatalf("incomplete or unredacted progress: %q", progress)
				}
				if tc.disappears {
					if err != nil || !strings.Contains(progress, "namespace lab deleted in 1m05s") {
						t.Fatalf("expected verified absence, got %v and %q", err, progress)
					}
				} else if !errors.Is(err, kube.ErrNamespaceRemains) || !strings.Contains(err.Error(), "finalizers remaining on [private]") ||
					strings.Contains(err.Error(), "fixture-private") || time.Since(started) != bound {
					t.Fatalf("expected a bounded and redacted cleanup failure, got %v after %v", err, time.Since(started))
				}
			})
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
