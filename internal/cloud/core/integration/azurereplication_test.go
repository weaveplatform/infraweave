package integration

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"
)

// lagging is a Graph that answers fail for the first n calls on an
// application, and the operation it was asked for after them.
type lagging struct {
	Applications
	fail  error
	n     int
	calls []string
}

func (l *lagging) call(op string) error {
	l.calls = append(l.calls, op)
	if len(l.calls) <= l.n {
		return l.fail
	}
	return nil
}

func (l *lagging) Delete(context.Context, string) error { return l.call("delete") }

func (l *lagging) AddPassword(context.Context, string, time.Time) (ClientSecret, error) {
	return ClientSecret{KeyID: "key"}, l.call("add password")
}

func (l *lagging) RemovePassword(context.Context, string, string) error {
	return l.call("remove password")
}

func (l *lagging) Passwords(context.Context, string) ([]string, error) {
	return []string{"key"}, l.call("passwords")
}

func (l *lagging) FederatedCredentials(context.Context, string) ([]FederatedCredential, error) {
	return []FederatedCredential{{Name: "c"}}, l.call("credentials")
}

func (l *lagging) AddFederatedCredential(context.Context, string, FederatedCredential) error {
	return l.call("add credential")
}

func (l *lagging) DeleteFederatedCredential(context.Context, string, string) error {
	return l.call("delete credential")
}

// lagUnit is a service over l whose waits only advance its clock.
func lagUnit(l *lagging) (svc *Service, waits *[]time.Duration, created time.Time) {
	created = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	now := created
	waits = &[]time.Duration{}
	svc = &Service{apps: l, now: func() time.Time { return now }, wait: func(_ context.Context, d time.Duration) error {
		*waits = append(*waits, d)
		now = now.Add(d)
		return nil
	}}
	return svc, waits, created
}

func denied() *GraphFailure {
	return &GraphFailure{Status: http.StatusForbidden, Code: "Authorization_RequestDenied", Err: errDown}
}

func missing() *GraphFailure {
	return &GraphFailure{Status: http.StatusNotFound, Code: "Request_ResourceNotFound", Err: errDown}
}

func TestUnitEveryGraphCallOnAnApplicationJustCreatedIsRetriedUntilItReplicates(t *testing.T) {
	for name, call := range map[string]func(context.Context, Applications) error{
		"delete": func(ctx context.Context, a Applications) error { return a.Delete(ctx, "id") },
		"add password": func(ctx context.Context, a Applications) error {
			pw, err := a.AddPassword(ctx, "id", time.Time{})
			if err == nil && pw.KeyID != "key" {
				return errors.New("no password")
			}
			return err
		},
		"remove password": func(ctx context.Context, a Applications) error { return a.RemovePassword(ctx, "id", "key") },
		"passwords": func(ctx context.Context, a Applications) error {
			keys, err := a.Passwords(ctx, "id")
			if err == nil && len(keys) != 1 {
				return errors.New("no key")
			}
			return err
		},
		"credentials": func(ctx context.Context, a Applications) error {
			held, err := a.FederatedCredentials(ctx, "id")
			if err == nil && len(held) != 1 {
				return errors.New("no credential")
			}
			return err
		},
		"add credential": func(ctx context.Context, a Applications) error {
			return a.AddFederatedCredential(ctx, "id", FederatedCredential{})
		},
		"delete credential": func(ctx context.Context, a Applications) error { return a.DeleteFederatedCredential(ctx, "id", "c") },
	} {
		for _, fail := range []error{denied(), missing()} {
			l := &lagging{fail: fail, n: 2}
			svc, waits, created := lagUnit(l)
			if err := call(t.Context(), svc.appsOf(AzureIntegration{CreatedAt: created})); err != nil {
				t.Errorf("%s after %v = %v", name, fail, err)
			}
			if !slices.Equal(l.calls, []string{name, name, name}) || !slices.Equal(*waits, []time.Duration{azureRetryEvery, azureRetryEvery}) {
				t.Errorf("%s: calls %v, waits %v", name, l.calls, *waits)
			}
		}
	}
}

func TestUnitAGraphRefusalThatIsNoReplicationDelayIsAnsweredAtOnce(t *testing.T) {
	signIn := denied()
	signIn.SignIn = true
	for name, c := range map[string]struct {
		fail error
		age  time.Duration
	}{
		"a missing permission on an application that has replicated": {denied(), azurePropagation},
		"an application long gone":                                   {missing(), azurePropagation},
		"another refusal":                                            {&GraphFailure{Status: http.StatusForbidden, Code: "Directory_QuotaExceeded", Err: errDown}, 0},
		"the operator's own sign-in":                                 {signIn, 0},
		"no answer":                                                  {&GraphFailure{Err: errDown}, 0},
		"another error":                                              {errDown, 0},
	} {
		l := &lagging{fail: c.fail, n: 1}
		svc, waits, created := lagUnit(l)
		if err := svc.appsOf(AzureIntegration{CreatedAt: created.Add(-c.age)}).Delete(t.Context(), "id"); !errors.Is(err, c.fail) || len(*waits) != 0 {
			t.Errorf("%s: %v after %d waits", name, err, len(*waits))
		}
	}
}

func TestUnitALastingGraphRefusalIsAnsweredWithGraphsOwnFailure(t *testing.T) {
	l := &lagging{fail: denied(), n: 1000}
	svc, waits, created := lagUnit(l)
	if err := svc.appsOf(AzureIntegration{CreatedAt: created}).Delete(t.Context(), "id"); !errors.Is(err, l.fail) || len(*waits) != int(azureRetryFor/azureRetryEvery) {
		t.Fatalf("a lasting refusal = %v after %d waits", err, len(*waits))
	}
	// A request that ends while waiting still says what Graph answered.
	svc, _, created = lagUnit(l)
	svc.wait = func(context.Context, time.Duration) error { return context.Canceled }
	if err := svc.appsOf(AzureIntegration{CreatedAt: created}).Delete(t.Context(), "id"); !errors.Is(err, l.fail) {
		t.Fatalf("a cancelled wait = %v", err)
	}
}
