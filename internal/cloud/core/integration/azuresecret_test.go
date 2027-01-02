package integration

import (
	"context"
	"net/http"
	"testing"
	"time"

	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// secretStore holds one client secret integration, and the service
// principal recorded for it.
type secretStore struct {
	AzureStore
	i         AzureIntegration
	principal string
}

func (s *secretStore) Get(context.Context, kernel.AccountID, kernel.ULID, Lock) (AzureIntegration, error) {
	return s.i, nil
}

func (s *secretStore) Secret(context.Context, kernel.AccountID, kernel.ULID) (Secret, error) {
	return "s3cret", nil
}

func (s *secretStore) SetServicePrincipal(_ context.Context, _ kernel.AccountID, _ kernel.ULID, id string) error {
	s.principal = id
	return nil
}

// signIns is an Entra ID that refuses the first n sign-ins with fail.
type signIns struct {
	Applications
	fail  error
	n     int
	calls int
}

func (a *signIns) ServicePrincipal(context.Context, string, string, Secret) (string, error) {
	a.calls++
	if a.calls <= a.n {
		return "", a.fail
	}
	return "principal", nil
}

func entraRefusal(code string) *GraphFailure {
	return &GraphFailure{Status: http.StatusUnauthorized, Code: code, SignIn: true, Err: errDown}
}

func TestUnitARunIsHandedAClientSecretOnceEntraAcceptsIt(t *testing.T) {
	now := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	known := "principal"
	unknownSecret, noConsent := entraRefusal("AADSTS7000215"), entraRefusal("AADSTS7000229")
	for name, c := range map[string]struct {
		fail      error
		refusals  int
		age       time.Duration
		principal *string
		calls     int
		waited    time.Duration
	}{
		"a secret Entra knows":                             {calls: 1},
		"a new secret Entra does not know yet":             {fail: unknownSecret, refusals: 3, calls: 4, waited: 6 * time.Second},
		"a secret just rotated":                            {fail: unknownSecret, refusals: 1, principal: &known, calls: 2, waited: 2 * time.Second},
		"a new secret Entra never accepts":                 {fail: unknownSecret, refusals: 100, calls: 11, waited: 20 * time.Second},
		"an older secret Entra refuses":                    {fail: unknownSecret, refusals: 100, age: azurePropagation, calls: 1},
		"a new secret in a tenant that has not consented":  {fail: noConsent, refusals: 100, calls: 1},
		"an older secret whose service principal is known": {age: azurePropagation, principal: &known},
	} {
		t.Run(name, func(t *testing.T) {
			clock, waited := now, time.Duration(0)
			at := now.Add(-c.age)
			store := &secretStore{i: AzureIntegration{Credential: CredentialClientSecret, SecretAt: &at, ServicePrincipal: c.principal}}
			apps := &signIns{fail: c.fail, n: c.refusals}
			svc := &Service{azure: store, apps: apps, now: func() time.Time { return clock }, wait: func(_ context.Context, d time.Duration) error {
				clock, waited = clock.Add(d), waited+d
				return nil
			}}
			vars, _, err := svc.azurePhase(t.Context(), kernel.AccountID{}, phaseTarget{azure: []Attachment{{Read: true}}}, Read)
			if err != nil {
				t.Fatal(err)
			}
			if last := vars[len(vars)-1]; last.Name != cloudapi.ARMClientSecret || last.Value != "s3cret" {
				t.Errorf("the run is handed %s", last.Name)
			}
			if apps.calls != c.calls || waited != c.waited {
				t.Errorf("%d sign-ins over %s, want %d over %s", apps.calls, waited, c.calls, c.waited)
			}
			if accepted := c.principal == nil && c.calls > c.refusals; (store.principal == "principal") != accepted {
				t.Errorf("recorded the service principal %q", store.principal)
			}
		})
	}
}
