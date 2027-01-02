package integration

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	workersapi "github.com/weaveplatform/infraweave/internal/workers/api"
)

// errDown is a dependency that fails.
var errDown = errors.New("down")

// unitTx is a transaction that commits and rolls back nothing; the
// fakes below keep their rows in memory.
type unitTx struct{ pgx.Tx }

func (unitTx) Commit(context.Context) error   { return nil }
func (unitTx) Rollback(context.Context) error { return nil }

type unitDB struct{}

func (unitDB) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) { return unitTx{}, nil }

// unitStore is the AWS and Azure stores with no integration, and the
// audit trail's actions.
type unitStore struct {
	Store
	audits []kernel.AuditEntry
}

func (*unitStore) Attachments(context.Context, kernel.AccountID, []kernel.ULID, bool) (map[kernel.ULID][]Attachment, error) {
	return map[kernel.ULID][]Attachment{}, nil
}

func (*unitStore) Labelled(context.Context, kernel.AccountID, []kernel.ULID, []string) ([]Integration, error) {
	return nil, nil
}

func (u *unitStore) Audit(_ context.Context, e kernel.AuditEntry) error {
	u.audits = append(u.audits, e)
	return nil
}

type unitAzure struct{ AzureStore }

func (unitAzure) Attachments(context.Context, kernel.AccountID, []kernel.ULID, bool) (map[kernel.ULID][]Attachment, error) {
	return map[kernel.ULID][]Attachment{}, nil
}

func (unitAzure) Labelled(context.Context, kernel.AccountID, []kernel.ULID, []string) ([]AzureIntegration, error) {
	return nil, nil
}

// unitGCP keeps Google Cloud integrations by stack; racing, when set, is
// stored as the first read answers, as a concurrent create would.
type unitGCP struct {
	rows   map[kernel.ULID]GCPIntegration
	err    error
	racing *GCPIntegration
}

func (u *unitGCP) GetGCP(_ context.Context, _ kernel.AccountID, stack kernel.ULID) (GCPIntegration, error) {
	if u.err != nil {
		return GCPIntegration{}, u.err
	}
	if r := u.racing; r != nil {
		u.racing = nil
		defer func() { u.rows[r.Stack] = *r }()
	}
	i, ok := u.rows[stack]
	if !ok {
		return GCPIntegration{}, ErrNotFound
	}
	return i, nil
}

func (u *unitGCP) PutGCP(_ context.Context, i GCPIntegration) error {
	u.rows[i.Stack] = i
	return nil
}

func (u *unitGCP) DeleteGCP(_ context.Context, _ kernel.AccountID, stack kernel.ULID) error {
	delete(u.rows, stack)
	return nil
}

func (u *unitGCP) GCPOf(_ context.Context, _ kernel.AccountID, stacks []kernel.ULID) (map[kernel.ULID]GCPIntegration, error) {
	out := map[kernel.ULID]GCPIntegration{}
	for _, id := range stacks {
		if i, ok := u.rows[id]; ok {
			out[id] = i
		}
	}
	return out, u.err
}

func (u *unitGCP) OldestGCP(context.Context, kernel.AccountID, int) ([]GCPIntegration, error) {
	return nil, u.err
}

// unitStacks holds one stack, which runs on pool, the public pool when
// nil.
type unitStacks struct {
	stacksapi.Stacks
	st   stacksapi.Stack
	pool *kernel.ULID
	err  error
}

func (u *unitStacks) Settings(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Settings, error) {
	return stacksapi.Settings{Stack: u.st, WorkerPool: u.pool}, u.err
}

// unitPools holds the identities the account's private pools declare,
// or fails with err.
type unitPools struct {
	pools map[kernel.ULID]workersapi.PoolIdentity
	err   error
}

func (u *unitPools) PoolIdentities(_ context.Context, _ kernel.AccountID, ids []kernel.ULID) (map[kernel.ULID]workersapi.PoolIdentity, error) {
	out := map[kernel.ULID]workersapi.PoolIdentity{}
	for _, id := range ids {
		if p, ok := u.pools[id]; ok {
			out[id] = p
		}
	}
	return out, u.err
}

func (u *unitStacks) Get(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Stack, error) {
	return u.st, nil
}

func (u *unitStacks) BySlug(_ context.Context, _ kernel.AccountID, slug string) (stacksapi.Stack, error) {
	if slug != u.st.Slug {
		return stacksapi.Stack{}, stacksapi.ErrNotFound
	}
	return u.st, nil
}

func (*unitStacks) Hold(context.Context, kernel.AccountID, kernel.ULID) error { return nil }

func (*unitStacks) Labels(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]string, error) {
	return map[kernel.ULID][]string{}, nil
}

type unitSpaces struct{ accessapi.Spaces }

func (unitSpaces) Tree(context.Context, kernel.AccountID) ([]accessapi.SpaceNode, error) {
	return nil, nil
}

func (unitSpaces) Hold(context.Context, kernel.AccountID, kernel.ULID) error { return nil }

type unitAccounts struct{ accessapi.Accounts }

func (unitAccounts) Slug(context.Context, kernel.AccountID) (string, error) { return "acme", nil }

// unitServiceAccounts is the installation's Google Cloud identity: the
// accounts it created and the calls it answered, and the next calls'
// refusal, as gcpfake's FailNext makes them.
type unitServiceAccounts struct {
	created map[string]ServiceAccount
	calls   []string
	fail    *GCPRefused
	failN   int
	// unread is how many more reads answer 404, as IAM does before it has
	// replicated an account; refuseReads refuses every read.
	unread      int
	refuseReads *GCPRefused
}

func (u *unitServiceAccounts) failing() error {
	if u.failN == 0 {
		return nil
	}
	u.failN--
	return u.fail
}

// FailNext refuses the next n calls with Google's status and reason.
func (u *unitServiceAccounts) FailNext(status int, reason string, n int) {
	u.fail, u.failN = &GCPRefused{Status: status, Reason: reason, Err: errDown}, n
}

func (u *unitServiceAccounts) Create(_ context.Context, id, display, description string) (ServiceAccount, error) {
	u.calls = append(u.calls, fmt.Sprintf("create %s %s %s", id, display, description))
	if err := u.failing(); err != nil {
		return ServiceAccount{}, err
	}
	a := ServiceAccount{Email: id + "@installation.iam.gserviceaccount.com", UniqueID: "100000000000000000001"}
	if _, taken := u.created[a.Email]; taken {
		return ServiceAccount{Email: a.Email}, nil
	}
	u.created[a.Email] = a
	return a, nil
}

func (u *unitServiceAccounts) Get(_ context.Context, email string) (ServiceAccount, error) {
	u.calls = append(u.calls, "get "+email)
	if err := u.failing(); err != nil {
		return ServiceAccount{}, err
	}
	if u.refuseReads != nil {
		return ServiceAccount{}, u.refuseReads
	}
	if u.unread > 0 {
		u.unread--
		return ServiceAccount{}, &GCPRefused{Status: http.StatusNotFound, Reason: "NOT_FOUND", Message: "Unknown service account", Err: errDown}
	}
	return u.created[email], nil
}

func (u *unitServiceAccounts) Delete(_ context.Context, email string) error {
	u.calls = append(u.calls, "delete "+email)
	if err := u.failing(); err != nil {
		return err
	}
	delete(u.created, email)
	return nil
}

func (u *unitServiceAccounts) Token(_ context.Context, email string, scopes []string, lifetime time.Duration) (AccessToken, error) {
	u.calls = append(u.calls, fmt.Sprintf("token %s %s %s", email, strings.Join(scopes, ","), lifetime))
	if err := u.failing(); err != nil {
		return AccessToken{}, err
	}
	return AccessToken{Value: "ya29.minted-" + email}, nil
}

// gcpUnit is a service over the fakes, with the stack infra and the
// installation's Google Cloud identity, none without one; now is its
// clock and waits the waits it made.
type gcpUnit struct {
	svc    *Service
	store  *unitStore
	stacks *unitStacks
	pools  *unitPools
	gcp    *unitGCP
	sas    *unitServiceAccounts
	st     stacksapi.Stack
	p      kernel.Principal
	now    time.Time
	waits  []time.Duration
}

func newGCPUnit(t *testing.T, project bool) *gcpUnit {
	t.Helper()
	acct := kernel.NewAccountID()
	u := &gcpUnit{
		store: &unitStore{}, gcp: &unitGCP{rows: map[kernel.ULID]GCPIntegration{}},
		st:  stacksapi.Stack{ID: mustULID(t, "01JC0000000000000000000000"), Account: acct, Slug: "infra", Space: acct.ULID},
		p:   kernel.Principal{Kind: kernel.PrincipalAPIKey, ActorID: kernel.NewULID(), AccountID: acct, Login: "admin"},
		now: time.Unix(1_800_000_000, 0),
	}
	u.stacks = &unitStacks{st: u.st}
	u.pools = &unitPools{pools: map[kernel.ULID]workersapi.PoolIdentity{}}
	d := Deps{
		Store: u.store, Azure: unitAzure{}, GCP: u.gcp, DB: unitDB{}, Spaces: unitSpaces{},
		Accounts: unitAccounts{}, Stacks: u.stacks, Pools: u.pools, Now: func() time.Time { return u.now },
	}
	if project {
		u.sas = &unitServiceAccounts{created: map[string]ServiceAccount{}}
		d.ServiceAccounts = u.sas
	}
	u.svc = New(d)
	u.svc.wait = func(_ context.Context, d time.Duration) error {
		u.waits = append(u.waits, d)
		u.now = u.now.Add(d)
		return nil
	}
	return u
}

var (
	compute  = []string{"https://www.googleapis.com/auth/compute"}
	platform = []string{"https://www.googleapis.com/auth/cloud-platform", "https://www.googleapis.com/auth/userinfo.email"}
)

func TestUnitSetGCPKeepsTheAccountWhenTheIntegrationExists(t *testing.T) {
	u := newGCPUnit(t, true)
	ctx := t.Context()
	first, err := u.svc.SetGCP(ctx, u.p, "infra", GCPInput{TokenScopes: compute})
	if err != nil {
		t.Fatal(err)
	}
	const email = "iw-01jc0000000000000000000000@installation.iam.gserviceaccount.com"
	if first.ServiceAccountEmail != email || first.ServiceAccountUniqueID != "100000000000000000001" ||
		!slices.Equal(first.TokenScopes, compute) || first.Version != 1 || !first.Created.Equal(u.now) {
		t.Fatalf("first = %+v", first)
	}
	if len(GCPAccountID(u.st.ID)) != 29 {
		t.Fatalf("account ID %s", GCPAccountID(u.st.ID))
	}
	u.now = u.now.Add(time.Hour)
	second, err := u.svc.SetGCP(ctx, u.p, "infra", GCPInput{TokenScopes: platform})
	if err != nil {
		t.Fatal(err)
	}
	if second.ServiceAccountEmail != email || !slices.Equal(second.TokenScopes, platform) || second.Version != 2 ||
		!second.Created.Equal(first.Created) || !second.Updated.Equal(u.now) {
		t.Fatalf("second = %+v", second)
	}
	if want := []string{
		"create iw-01jc0000000000000000000000 infra infraweave-acme-01JC0000000000000000000000", "get " + email,
	}; !slices.Equal(u.sas.calls, want) {
		t.Fatalf("Google Cloud was called %v", u.sas.calls)
	}
	if len(u.store.audits) != 2 {
		t.Fatalf("audits = %+v", u.store.audits)
	}
	for _, e := range u.store.audits {
		if e.Action != GCPActionCreate || e.AffectedResource.Type != "STACK" || e.AffectedResource.ID != u.st.ID.String() ||
			strings.Contains(string(e.Body), "ya29") {
			t.Fatalf("audit = %+v", e)
		}
	}
	// A failed create stores nothing.
	other := newGCPUnit(t, true)
	other.sas.FailNext(http.StatusForbidden, "PERMISSION_DENIED", 1)
	if _, err := other.svc.SetGCP(ctx, other.p, "infra", GCPInput{TokenScopes: compute}); !errors.As(err, new(*GCPRefused)) ||
		len(other.gcp.rows) != 0 {
		t.Fatalf("a refused create = %v, rows %v", err, other.gcp.rows)
	}
	if _, err := other.svc.SetGCP(ctx, other.p, "web", GCPInput{TokenScopes: compute}); !errors.As(err, new(*Missing)) {
		t.Fatalf("an unknown stack = %v", err)
	}
	other.gcp.err = errDown
	if _, err := other.svc.SetGCP(ctx, other.p, "infra", GCPInput{TokenScopes: compute}); !errors.Is(err, errDown) {
		t.Fatalf("the store down = %v", err)
	}
	if GCPDisplayName(strings.Repeat("s", 120)) != strings.Repeat("s", 100) {
		t.Fatal("a long slug is not cut at 100 characters")
	}
}

func TestUnitSetGCPRefusesScopesThatAreNotGCPScopes(t *testing.T) {
	u := newGCPUnit(t, true)
	for _, c := range []struct {
		scopes   []string
		pointers []string
	}{
		{nil, []string{"/tokenScopes"}},
		{[]string{}, []string{"/tokenScopes"}},
		{[]string{""}, []string{"/tokenScopes/0"}},
		{[]string{"cloud-platform"}, []string{"/tokenScopes/0"}},
		{[]string{"https://www.googleapis.com/auth/"}, []string{"/tokenScopes/0"}},
		{[]string{"http://www.googleapis.com/auth/compute"}, []string{"/tokenScopes/0"}},
		{[]string{"https://www.googleapis.com/auth/compute openid"}, []string{"/tokenScopes/0"}},
		{[]string{compute[0], "openid", compute[0]}, []string{"/tokenScopes/1", "/tokenScopes/2"}},
	} {
		_, err := u.svc.SetGCP(t.Context(), u.p, "infra", GCPInput{TokenScopes: c.scopes})
		inv, ok := errors.AsType[*kernel.Invalid](err)
		if !ok {
			t.Fatalf("%q: %v", c.scopes, err)
		}
		var got []string
		for _, e := range inv.Errors {
			got = append(got, e.Pointer)
		}
		if !slices.Equal(got, c.pointers) {
			t.Errorf("%q: pointers %v, want %v", c.scopes, got, c.pointers)
		}
	}
	if len(u.sas.calls) != 0 || len(u.gcp.rows) != 0 {
		t.Fatalf("a refused input reached Google Cloud or the store: %v", u.sas.calls)
	}
}

func TestUnitForPhaseHandsTheMintedTokenOnBothSides(t *testing.T) {
	u := newGCPUnit(t, true)
	ctx := t.Context()
	i, err := u.svc.SetGCP(ctx, u.p, "infra", GCPInput{TokenScopes: platform})
	if err != nil {
		t.Fatal(err)
	}
	// IAM has not yet replicated the account seconds after its creation.
	u.sas.FailNext(http.StatusNotFound, "NOT_FOUND", 2)
	for _, scope := range []cloudapi.Scope{cloudapi.ScopeRead, cloudapi.ScopeWrite} {
		ph, err := u.svc.ForPhase(ctx, cloudapi.PhaseRequest{Account: u.st.Account, Stack: u.st.ID, Run: kernel.NewULID(), Scope: scope})
		want := []cloudapi.Variable{{Name: cloudapi.GCPAccessToken, Value: "ya29.minted-" + i.ServiceAccountEmail, Secret: true}}
		if err != nil || !slices.Equal(ph.Environment, want) || ph.AzureExchange != nil || len(ph.WorkerAssumptions) != 0 {
			t.Fatalf("%s: %+v, %v", scope, ph, err)
		}
	}
	tokens := slices.DeleteFunc(slices.Clone(u.sas.calls), func(c string) bool { return !strings.HasPrefix(c, "token ") })
	if want := "token " + i.ServiceAccountEmail + " " + strings.Join(platform, ",") + " 1h0m0s"; len(tokens) != 4 || tokens[3] != want {
		t.Fatalf("token calls %v", tokens)
	}
	if !slices.Equal(u.waits, []time.Duration{gcpRetryEvery, gcpRetryEvery}) {
		t.Fatalf("waits %v", u.waits)
	}
	vars, err := u.svc.gcpStore.GCPOf(ctx, u.st.Account, []kernel.ULID{u.st.ID})
	if err != nil || len(vars) != 1 {
		t.Fatalf("GCPOf = %v, %v", vars, err)
	}
	// A stack whose worker generates the token has no computed variable,
	// and a stack without an integration receives nothing.
	worker := u.gcp.rows[u.st.ID]
	worker.Worker = true
	u.gcp.rows[u.st.ID] = worker
	out := map[kernel.ULID][]string{}
	if err := u.svc.gcpVariables(ctx, u.st.Account, []kernel.ULID{u.st.ID}, out); err != nil || len(out) != 0 {
		t.Fatalf("a worker's integration's variables = %v, %v", out, err)
	}
	delete(u.gcp.rows, u.st.ID)
	if ph, err := u.svc.ForPhase(ctx, cloudapi.PhaseRequest{Account: u.st.Account, Stack: u.st.ID, Scope: cloudapi.ScopeWrite}); err != nil ||
		len(ph.Environment) != 0 {
		t.Fatalf("no integration = %+v, %v", ph, err)
	}
}

func TestUnitARefusedTokenFailsThePhaseNamingTheIntegration(t *testing.T) {
	u := newGCPUnit(t, true)
	ctx := t.Context()
	i, err := u.svc.SetGCP(ctx, u.p, "infra", GCPInput{TokenScopes: compute})
	if err != nil {
		t.Fatal(err)
	}
	read := cloudapi.PhaseRequest{Account: u.st.Account, Stack: u.st.ID, Run: kernel.NewULID(), Scope: cloudapi.ScopeRead}
	u.sas.FailNext(http.StatusForbidden, "PERMISSION_DENIED", 1)
	_, err = u.svc.ForPhase(ctx, read)
	want := "Google Cloud integration of stack infra could not mint a token for " + i.ServiceAccountEmail +
		": Google Cloud answered 403 PERMISSION_DENIED."
	if inv, ok := errors.AsType[*kernel.Invalid](err); !ok || inv.Detail != want {
		t.Fatalf("a refusal = %v", err)
	}
	// An account older than replication takes is not retried, and a call
	// that got no answer names none.
	u.now = u.now.Add(gcpPropagation)
	u.sas.FailNext(http.StatusNotFound, "NOT_FOUND", 1)
	if _, err := u.svc.ForPhase(ctx, read); err == nil || !strings.Contains(err.Error(), "answered 404 NOT_FOUND") || len(u.waits) != 0 {
		t.Fatalf("an old account's 404 = %v, waits %v", err, u.waits)
	}
	u.sas.fail, u.sas.failN = &GCPRefused{Err: errDown}, 1
	if _, err := u.svc.ForPhase(ctx, read); err == nil || !strings.HasSuffix(err.Error(), ": Google Cloud did not answer.") {
		t.Fatalf("no answer = %v", err)
	}
	// IAM still answering 404 after a minute fails the phase.
	u.now = i.Created
	u.sas.FailNext(http.StatusNotFound, "NOT_FOUND", 1000)
	if _, err := u.svc.ForPhase(ctx, read); err == nil || !strings.Contains(err.Error(), "404 NOT_FOUND") || len(u.waits) != 30 {
		t.Fatalf("a lasting 404 = %v after %d waits", err, len(u.waits))
	}
	u.sas.failN = 0
	u.gcp.err = errDown
	if _, err := u.svc.ForPhase(ctx, read); !errors.Is(err, errDown) {
		t.Fatalf("the store down = %v", err)
	}
	if err := u.svc.gcpVariables(ctx, u.st.Account, nil, map[kernel.ULID][]string{}); !errors.Is(err, errDown) {
		t.Fatalf("variables with the store down = %v", err)
	}
	// A wait that ends with its request fails the phase with its cause.
	u.gcp.err = nil
	u.svc.wait = sleep
	u.now = i.Created
	u.sas.FailNext(http.StatusNotFound, "NOT_FOUND", 1)
	done, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := u.svc.ForPhase(done, read); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled wait = %v", err)
	}
	if err := sleep(ctx, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	r := &GCPRefused{Status: http.StatusBadRequest, Err: errDown}
	if r.Detail() != "Google Cloud answered 400" || !strings.Contains(r.Error(), "400") || !errors.Is(r, errDown) ||
		!strings.Contains((&GCPRefused{Err: errDown}).Error(), "did not answer") {
		t.Fatalf("refusal %q %q", r.Detail(), r.Error())
	}
}

func TestUnitWithoutAProjectEveryGCPOperationIsUnsupported(t *testing.T) {
	u := newGCPUnit(t, false)
	ctx := t.Context()
	if u.svc.GCPEnabled() {
		t.Fatal("an installation without a project creates Google Cloud integrations")
	}
	if _, err := u.svc.SetGCP(ctx, u.p, "infra", GCPInput{TokenScopes: compute}); !errors.Is(err, ErrGCPUnsupported) {
		t.Fatalf("SetGCP = %v", err)
	}
	if _, _, err := u.svc.DeleteGCP(ctx, u.p, "infra"); !errors.Is(err, ErrGCPUnsupported) {
		t.Fatalf("DeleteGCP = %v", err)
	}
	// An integration stored before cloud.gcp lost its project fails its
	// stack's phases, naming the setting, and goes with its stack.
	u.gcp.rows[u.st.ID] = GCPIntegration{Account: u.st.Account, Stack: u.st.ID, ServiceAccountEmail: "x@installation.iam.gserviceaccount.com", TokenScopes: compute}
	_, err := u.svc.ForPhase(ctx, cloudapi.PhaseRequest{Account: u.st.Account, Stack: u.st.ID, Scope: cloudapi.ScopeRead})
	if inv, ok := errors.AsType[*kernel.Invalid](err); !ok || !strings.Contains(inv.Detail, "no Google Cloud project in cloud.gcp") {
		t.Fatalf("ForPhase = %v", err)
	}
	if err := u.svc.deleteStackGCP(ctx, u.st); err != nil || len(u.gcp.rows) != 0 {
		t.Fatalf("deleteStackGCP = %v, rows %v", err, u.gcp.rows)
	}
}

func TestUnitDeleteGCPDeletesTheAccountThenTheIntegration(t *testing.T) {
	u := newGCPUnit(t, true)
	ctx := t.Context()
	if _, found, err := u.svc.DeleteGCP(ctx, u.p, "infra"); found || err != nil {
		t.Fatalf("no integration = %t %v", found, err)
	}
	i, err := u.svc.SetGCP(ctx, u.p, "infra", GCPInput{TokenScopes: compute})
	if err != nil {
		t.Fatal(err)
	}
	u.sas.FailNext(http.StatusInternalServerError, "INTERNAL", 1)
	if _, _, err := u.svc.DeleteGCP(ctx, u.p, "infra"); err == nil || len(u.gcp.rows) != 1 {
		t.Fatalf("a failed delete = %v, rows %v", err, u.gcp.rows)
	}
	got, found, err := u.svc.DeleteGCP(ctx, u.p, "infra")
	if err != nil || !found || got.ServiceAccountEmail != i.ServiceAccountEmail || len(u.gcp.rows) != 0 || len(u.sas.created) != 0 {
		t.Fatalf("DeleteGCP = %+v %t %v", got, found, err)
	}
	if last := u.store.audits[len(u.store.audits)-1]; last.Action != GCPActionDelete {
		t.Fatalf("audit = %+v", last)
	}
	if _, _, err := u.svc.DeleteGCP(ctx, u.p, "web"); !errors.As(err, new(*Missing)) {
		t.Fatalf("an unknown stack = %v", err)
	}
	u.gcp.err = errDown
	if _, _, err := u.svc.DeleteGCP(ctx, u.p, "infra"); !errors.Is(err, errDown) {
		t.Fatalf("the store down = %v", err)
	}
}

// A service constructed without a store of Google Cloud integrations
// holds none: a stack's phase receives no token, and the store refuses
// to keep one.
func TestUnitAServiceWithoutAGCPStoreHoldsNoIntegration(t *testing.T) {
	svc := New(Deps{})
	ctx := t.Context()
	acct, stack := kernel.NewAccountID(), kernel.NewULID()
	if _, found, err := svc.GCPForStack(ctx, acct, stack); found || err != nil {
		t.Fatalf("GCPForStack = %v, %v", found, err)
	}
	if all, err := svc.GCPIntegrations(ctx, acct, []kernel.ULID{stack}); len(all) != 0 || err != nil {
		t.Fatalf("GCPIntegrations = %v, %v", all, err)
	}
	if done, err := svc.PurgeGCP(ctx, acct, 10); !done || err != nil {
		t.Fatalf("PurgeGCP = %v, %v", done, err)
	}
	if err := svc.gcpStore.PutGCP(ctx, GCPIntegration{}); !errors.Is(err, errNoGCPStore) {
		t.Fatalf("PutGCP = %v", err)
	}
	if err := svc.gcpStore.DeleteGCP(ctx, acct, stack); err != nil {
		t.Fatal(err)
	}
}

// The customer's provider and service account of a worker-generated
// integration.
const (
	wifProvider = "projects/123456789012/locations/global/workloadIdentityPools/workers/providers/aws-hosts"
	customerSA  = "deploy@customer.iam.gserviceaccount.com"
)

// workerInput is a worker-generated integration's create.
func workerInput() GCPInput {
	return GCPInput{TokenScopes: compute, Worker: true, WorkloadIdentityProvider: wifProvider, ServiceAccountEmail: customerSA}
}

// onPool puts the unit's stack on a pool named Builders that declares an
// identity of provider, none when empty, and answers the pool's ID.
func (u *gcpUnit) onPool(t *testing.T, provider workersapi.IdentityProvider) kernel.ULID {
	t.Helper()
	pool := mustULID(t, "01JC0000000000000000000009")
	u.stacks.pool = &pool
	p := workersapi.PoolIdentity{ID: pool, Name: "Builders"}
	if provider != "" {
		p.Identity = &workersapi.WorkerIdentity{Provider: provider, Issuer: "https://issuer.example", Subject: "workers"}
	}
	u.pools.pools[pool] = p
	return pool
}

func TestUnitAWorkerGCPIntegrationAnswersAnExchangeAndNoVariable(t *testing.T) {
	// The installation has no project: a worker-generated integration
	// needs none.
	u := newGCPUnit(t, false)
	ctx := t.Context()
	i, err := u.svc.SetGCP(ctx, u.p, "infra", workerInput())
	if err != nil {
		t.Fatal(err)
	}
	if !i.Worker || i.ServiceAccountEmail != customerSA || i.WorkloadIdentityProvider != wifProvider || i.Audience != "" ||
		i.ServiceAccountUniqueID != "" || !slices.Equal(i.TokenScopes, compute) || i.Version != 1 {
		t.Fatalf("SetGCP = %+v", i)
	}
	if body := string(u.store.audits[0].Body); !strings.Contains(body, `"generateCredentialsInWorker":true`) ||
		!strings.Contains(body, wifProvider) {
		t.Fatalf("audit body %s", body)
	}
	u.onPool(t, workersapi.IdentityAWSRole)
	for _, scope := range []cloudapi.Scope{cloudapi.ScopeRead, cloudapi.ScopeWrite} {
		ph, err := u.svc.ForPhase(ctx, cloudapi.PhaseRequest{Account: u.st.Account, Stack: u.st.ID, Run: kernel.NewULID(), Scope: scope})
		if err != nil {
			t.Fatalf("%s: %v", scope, err)
		}
		want := &cloudapi.GCPExchange{
			Integration: u.st.ID, IntegrationName: "gcp:infra", Audience: "//iam.googleapis.com/" + wifProvider,
			ServiceAccount: customerSA, Scopes: compute, LifetimeSeconds: 3600, Provider: cloudapi.IdentityAWSRole,
		}
		if len(ph.Environment) != 0 || ph.AzureExchange != nil || len(ph.WorkerAssumptions) != 0 ||
			ph.GCPExchange == nil || !reflect.DeepEqual(*ph.GCPExchange, *want) {
			t.Fatalf("%s: %+v", scope, ph)
		}
	}
	all, err := u.svc.GCPIntegrations(ctx, u.st.Account, []kernel.ULID{u.st.ID})
	if got := all[u.st.ID]; err != nil || !got.Worker || got.WorkloadIdentityProvider != wifProvider || got.ServiceAccountEmail != customerSA {
		t.Fatalf("GCPIntegrations = %+v, %v", all, err)
	}
	// Creating it again replaces its members; deleting it leaves the
	// customer's account alone.
	again := workerInput()
	again.ServiceAccountEmail, again.Audience = "other@customer.iam.gserviceaccount.com", "api://infraweave-gcp"
	if i, err = u.svc.SetGCP(ctx, u.p, "infra", again); err != nil || i.ServiceAccountEmail != again.ServiceAccountEmail ||
		i.Audience != again.Audience || i.Version != 2 {
		t.Fatalf("again = %+v, %v", i, err)
	}
	got, found, err := u.svc.DeleteGCP(ctx, u.p, "infra")
	if err != nil || !found || !got.Worker || len(u.gcp.rows) != 0 {
		t.Fatalf("DeleteGCP = %+v %t %v", got, found, err)
	}
	if _, _, err := u.svc.DeleteGCP(ctx, u.p, "infra"); !errors.Is(err, ErrGCPUnsupported) {
		t.Fatalf("no integration and no project = %v", err)
	}
	// Reading the stack or its pool fails the phase with that failure.
	if _, err := u.svc.SetGCP(ctx, u.p, "infra", workerInput()); err != nil {
		t.Fatal(err)
	}
	read := cloudapi.PhaseRequest{Account: u.st.Account, Stack: u.st.ID, Scope: cloudapi.ScopeRead}
	u.pools.err = errDown
	if _, err := u.svc.ForPhase(ctx, read); !errors.Is(err, errDown) {
		t.Fatalf("the pools down = %v", err)
	}
	u.stacks.err = errDown
	if _, err := u.svc.ForPhase(ctx, read); !errors.Is(err, errDown) {
		t.Fatalf("the stacks down = %v", err)
	}
	u.stacks.err = nil
	u.svc.pools = nil
	if _, err := u.svc.ForPhase(ctx, read); !errors.Is(err, errNoPools) {
		t.Fatalf("no pools = %v", err)
	}
}

func TestUnitAWorkerGCPIntegrationOnThePublicPoolIsRefused(t *testing.T) {
	u := newGCPUnit(t, false)
	ctx := t.Context()
	if _, err := u.svc.SetGCP(ctx, u.p, "infra", workerInput()); err != nil {
		t.Fatal(err)
	}
	_, err := u.svc.ForPhase(ctx, cloudapi.PhaseRequest{Account: u.st.Account, Stack: u.st.ID, Scope: cloudapi.ScopeRead})
	want := "Google Cloud integration gcp:infra presents the identity of the worker pool its stack runs on, " +
		"and stack infra runs on the public worker pool, which declares none."
	if inv, ok := errors.AsType[*kernel.Invalid](err); !ok || inv.Detail != want {
		t.Fatalf("ForPhase = %v", err)
	}
}

func TestUnitAWorkerGCPIntegrationOnAPoolWithoutAnIdentityIsRefused(t *testing.T) {
	u := newGCPUnit(t, false)
	ctx := t.Context()
	if _, err := u.svc.SetGCP(ctx, u.p, "infra", workerInput()); err != nil {
		t.Fatal(err)
	}
	pool := u.onPool(t, "")
	read := cloudapi.PhaseRequest{Account: u.st.Account, Stack: u.st.ID, Scope: cloudapi.ScopeRead}
	want := "Google Cloud integration gcp:infra presents the identity of the worker pool its stack runs on, " +
		"and worker pool Builders declares no identity."
	if _, err := u.svc.ForPhase(ctx, read); !isInvalid(err, want) {
		t.Fatalf("ForPhase = %v", err)
	}
	// A pool the account no longer holds is named by its ID.
	delete(u.pools.pools, pool)
	if _, err := u.svc.ForPhase(ctx, read); err == nil || !strings.Contains(err.Error(), "worker pool "+pool.String()+" declares no identity") {
		t.Fatalf("ForPhase = %v", err)
	}
}

func TestUnitAnAzurePoolNeedsATokenAudience(t *testing.T) {
	u := newGCPUnit(t, false)
	ctx := t.Context()
	if _, err := u.svc.SetGCP(ctx, u.p, "infra", workerInput()); err != nil {
		t.Fatal(err)
	}
	u.onPool(t, workersapi.IdentityAzureManaged)
	read := cloudapi.PhaseRequest{Account: u.st.Account, Stack: u.st.ID, Scope: cloudapi.ScopeRead}
	want := "Google Cloud integration gcp:infra presents the Azure managed identity of worker pool Builders, " +
		"which Entra ID issues a token for only with an audience, and the integration sets none."
	if _, err := u.svc.ForPhase(ctx, read); !isInvalid(err, want) {
		t.Fatalf("ForPhase = %v", err)
	}
	in := workerInput()
	in.Audience = "api://infraweave-gcp"
	if _, err := u.svc.SetGCP(ctx, u.p, "infra", in); err != nil {
		t.Fatal(err)
	}
	ph, err := u.svc.ForPhase(ctx, read)
	if err != nil || ph.GCPExchange == nil || ph.GCPExchange.TokenAudience != "api://infraweave-gcp" ||
		ph.GCPExchange.Provider != cloudapi.IdentityAzureManaged {
		t.Fatalf("ForPhase = %+v, %v", ph, err)
	}
	// Another provider's pool presents its own default audience, so the
	// integration's audience is not handed on.
	u.onPool(t, workersapi.IdentityGCPServiceAccount)
	if ph, err = u.svc.ForPhase(ctx, read); err != nil || ph.GCPExchange.TokenAudience != "" {
		t.Fatalf("ForPhase = %+v, %v", ph, err)
	}
}

// A cluster projects its workers' service account token for one audience,
// so Google Cloud is presented that token whatever audience the
// integration sets for a managed identity.
func TestUnitAKubernetesPoolPresentsItsProjectedTokensAudience(t *testing.T) {
	for _, audience := range []string{"", "api://infraweave-gcp"} {
		u := newGCPUnit(t, false)
		in := workerInput()
		in.Audience = audience
		if _, err := u.svc.SetGCP(t.Context(), u.p, "infra", in); err != nil {
			t.Fatal(err)
		}
		u.onPool(t, workersapi.IdentityKubernetesServiceAccount)
		ph, err := u.svc.ForPhase(t.Context(), cloudapi.PhaseRequest{Account: u.st.Account, Stack: u.st.ID, Scope: cloudapi.ScopeRead})
		if err != nil || ph.GCPExchange == nil || ph.GCPExchange.TokenAudience != TokenExchangeAudience ||
			ph.GCPExchange.Provider != cloudapi.IdentityKubernetesServiceAccount {
			t.Fatalf("audience %q: ForPhase = %+v, %v", audience, ph, err)
		}
	}
}

func TestUnitSwitchingAnIntegrationsModeIsRefused(t *testing.T) {
	u := newGCPUnit(t, true)
	ctx := t.Context()
	minted, err := u.svc.SetGCP(ctx, u.p, "infra", GCPInput{TokenScopes: compute})
	if err != nil {
		t.Fatal(err)
	}
	_, err = u.svc.SetGCP(ctx, u.p, "infra", workerInput())
	inv, ok := errors.AsType[*kernel.Invalid](err)
	if !ok || len(inv.Errors) != 1 || inv.Errors[0].Pointer != "/generateCredentialsInWorker" ||
		!strings.Contains(inv.Errors[0].Message, "delete the integration first") {
		t.Fatalf("to the worker = %v", err)
	}
	if got := u.gcp.rows[u.st.ID]; got.Worker || got.ServiceAccountEmail != minted.ServiceAccountEmail || len(u.sas.created) != 1 {
		t.Fatalf("the integration changed: %+v", got)
	}
	if _, _, err := u.svc.DeleteGCP(ctx, u.p, "infra"); err != nil {
		t.Fatal(err)
	}
	if _, err := u.svc.SetGCP(ctx, u.p, "infra", workerInput()); err != nil {
		t.Fatal(err)
	}
	_, err = u.svc.SetGCP(ctx, u.p, "infra", GCPInput{TokenScopes: compute})
	if inv, ok := errors.AsType[*kernel.Invalid](err); !ok || len(inv.Errors) != 1 ||
		!strings.Contains(inv.Errors[0].Message, "delete the integration before the installation creates a service account") {
		t.Fatalf("to the server = %v", err)
	}
	if !u.gcp.rows[u.st.ID].Worker || len(u.sas.created) != 0 {
		t.Fatalf("the integration changed: %+v", u.gcp.rows[u.st.ID])
	}
	// A server-minted integration whose project is gone cannot be deleted
	// through the installation.
	other := newGCPUnit(t, false)
	other.gcp.rows[other.st.ID] = GCPIntegration{Account: other.st.Account, Stack: other.st.ID, ServiceAccountEmail: "x@installation.iam.gserviceaccount.com", TokenScopes: compute}
	if _, _, err := other.svc.DeleteGCP(ctx, other.p, "infra"); !errors.Is(err, ErrGCPUnsupported) {
		t.Fatalf("DeleteGCP = %v", err)
	}
}

// A switch whose integration appears between the read and the write is
// refused all the same.
func TestUnitASwitchRacingACreateIsRefused(t *testing.T) {
	u := newGCPUnit(t, false)
	u.gcp.racing = &GCPIntegration{Account: u.st.Account, Stack: u.st.ID, ServiceAccountEmail: "x@installation.iam.gserviceaccount.com", TokenScopes: compute}
	_, err := u.svc.SetGCP(t.Context(), u.p, "infra", workerInput())
	if inv, ok := errors.AsType[*kernel.Invalid](err); !ok || inv.Errors[0].Pointer != "/generateCredentialsInWorker" {
		t.Fatalf("SetGCP = %v", err)
	}
}

func TestUnitSetGCPRefusesWorkerMembersByMode(t *testing.T) {
	u := newGCPUnit(t, true)
	for _, c := range []struct {
		in       GCPInput
		pointers []string
	}{
		{
			GCPInput{TokenScopes: compute, WorkloadIdentityProvider: wifProvider, ServiceAccountEmail: customerSA, Audience: "api://x"},
			[]string{"/workloadIdentityProvider", "/serviceAccountEmail", "/audience"},
		},
		{GCPInput{TokenScopes: compute, Worker: true}, []string{"/workloadIdentityProvider", "/serviceAccountEmail"}},
		{GCPInput{
			TokenScopes: compute, Worker: true, WorkloadIdentityProvider: "projects/p/locations/global/workloadIdentityPools/workers/providers/aws",
			ServiceAccountEmail: "deploy",
		}, []string{"/workloadIdentityProvider", "/serviceAccountEmail"}},
		{GCPInput{
			TokenScopes: []string{"compute"}, Worker: true, WorkloadIdentityProvider: wifProvider, ServiceAccountEmail: customerSA,
			Audience: "api://in fra",
		}, []string{"/tokenScopes/0", "/audience"}},
	} {
		_, err := u.svc.SetGCP(t.Context(), u.p, "infra", c.in)
		inv, ok := errors.AsType[*kernel.Invalid](err)
		if !ok {
			t.Fatalf("%+v: %v", c.in, err)
		}
		var got []string
		for _, e := range inv.Errors {
			got = append(got, e.Pointer)
		}
		if !slices.Equal(got, c.pointers) {
			t.Errorf("%+v: pointers %v, want %v", c.in, got, c.pointers)
		}
	}
	if len(u.sas.calls) != 0 || len(u.gcp.rows) != 0 {
		t.Fatalf("a refused input reached Google Cloud or the store: %v", u.sas.calls)
	}
}

// isInvalid reports whether err is a *kernel.Invalid whose detail is
// detail.
func isInvalid(err error, detail string) bool {
	inv, ok := errors.AsType[*kernel.Invalid](err)
	return ok && inv.Detail == detail
}

// IAM answers 404 for an account it has just created until it has
// replicated it, which a create waits out.
func TestUnitSetGCPAnswersOnceTheAccountIsReadable(t *testing.T) {
	u := newGCPUnit(t, true)
	ctx := t.Context()
	u.sas.unread = 2
	i, err := u.svc.SetGCP(ctx, u.p, "infra", GCPInput{TokenScopes: compute})
	if err != nil || i.ServiceAccountUniqueID == "" {
		t.Fatalf("SetGCP = %+v, %v", i, err)
	}
	if want := []time.Duration{gcpRetryEvery, gcpRetryEvery}; !slices.Equal(u.waits, want) {
		t.Fatalf("waits = %v", u.waits)
	}
}

// An account that stays unreadable belongs to a stored integration, so
// sending the create again waits for the same account and deleting the
// integration deletes it.
func TestUnitAnAccountThatStaysUnreadableKeepsItsIntegration(t *testing.T) {
	u := newGCPUnit(t, true)
	ctx := t.Context()
	in := GCPInput{TokenScopes: compute}
	u.sas.unread = 1000
	began := u.now
	_, err := u.svc.SetGCP(ctx, u.p, "infra", in)
	unreadable := func(name string, err error) {
		t.Helper()
		refused, ok := errors.AsType[*GCPRefused](err)
		if !errors.As(err, new(*GCPUnreadable)) || !ok || refused.Status != http.StatusNotFound || refused.Reason != "NOT_FOUND" {
			t.Fatalf("%s = %v", name, err)
		}
	}
	unreadable("a lasting 404", err)
	if took := u.now.Sub(began); took > gcpReadableFor || took < gcpReadableFor-gcpRetryEvery {
		t.Fatalf("a lasting 404 took %s", took)
	}
	if len(u.gcp.rows) != 1 || len(u.sas.created) != 1 {
		t.Fatalf("rows %v, accounts %v", u.gcp.rows, u.sas.created)
	}
	u.sas.unread = 1
	again, err := u.svc.SetGCP(ctx, u.p, "infra", in)
	if err != nil || again.Version != 2 {
		t.Fatalf("again = %+v, %v", again, err)
	}
	if creates := slices.DeleteFunc(slices.Clone(u.sas.calls), func(c string) bool { return !strings.HasPrefix(c, "create ") }); len(creates) != 1 {
		t.Fatalf("creates = %v", creates)
	}
	// A request that ends while it waits answers what Google Cloud said.
	u.sas.unread = 1000
	u.svc.wait = func(context.Context, time.Duration) error { return context.Canceled }
	_, err = u.svc.SetGCP(ctx, u.p, "infra", in)
	unreadable("a request that ended", err)
	// So does one whose last read ran out of time.
	u.svc.wait = func(context.Context, time.Duration) error {
		u.sas.unread = 0
		u.sas.fail, u.sas.failN = &GCPRefused{Err: context.DeadlineExceeded}, 1
		return nil
	}
	_, err = u.svc.SetGCP(ctx, u.p, "infra", in)
	unreadable("a read out of time", err)
	if _, found, err := u.svc.DeleteGCP(ctx, u.p, "infra"); !found || err != nil || len(u.sas.created) != 0 {
		t.Fatalf("DeleteGCP = %t %v, accounts %v", found, err, u.sas.created)
	}
}

// Another refusal of the read is no replication delay.
func TestUnitARefusedReadOfTheAccountIsNotRetried(t *testing.T) {
	u := newGCPUnit(t, true)
	u.sas.refuseReads = &GCPRefused{Status: http.StatusForbidden, Reason: "PERMISSION_DENIED", Message: "Permission denied.", Err: errDown}
	_, err := u.svc.SetGCP(t.Context(), u.p, "infra", GCPInput{TokenScopes: compute})
	if !errors.As(err, new(*GCPUnreadable)) || !strings.Contains(err.Error(), "403 PERMISSION_DENIED") || len(u.waits) != 0 || len(u.gcp.rows) != 1 {
		t.Fatalf("SetGCP = %v after %v, rows %v", err, u.waits, u.gcp.rows)
	}
	u.sas.refuseReads = &GCPRefused{Err: errDown}
	if _, err := u.svc.SetGCP(t.Context(), u.p, "infra", GCPInput{TokenScopes: compute}); !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("no answer = %v", err)
	}
}

// A create whose answer was lost left an account that Google Cloud
// answers 409 for, whose unique ID the integration needs from a read.
func TestUnitAnAccountALostCreateLeftIsReadBeforeItIsStored(t *testing.T) {
	u := newGCPUnit(t, true)
	ctx := t.Context()
	lost, err := u.sas.Create(ctx, GCPAccountID(u.st.ID), "", "")
	if err != nil {
		t.Fatal(err)
	}
	u.sas.unread = 1000
	if _, err := u.svc.SetGCP(ctx, u.p, "infra", GCPInput{TokenScopes: compute}); !errors.As(err, new(*GCPUnreadable)) || len(u.gcp.rows) != 0 {
		t.Fatalf("SetGCP = %v, rows %v", err, u.gcp.rows)
	}
	u.sas.unread = 1
	i, err := u.svc.SetGCP(ctx, u.p, "infra", GCPInput{TokenScopes: compute})
	if err != nil || i.ServiceAccountUniqueID != lost.UniqueID || i.ServiceAccountEmail != lost.Email {
		t.Fatalf("SetGCP = %+v, %v", i, err)
	}
}
