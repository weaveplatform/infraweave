package onboard

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/features/core/catalogue"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/pkg/client/api"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// run onboards against f into a fresh directory and keeps every journaled
// record and reported step.
type run struct {
	dir      string
	journal  []Record
	steps    []string
	record   Record
	err      error
	platform *fake
}

func onboardRun(t *testing.T, f *fake, mutate ...func(*Config)) *run {
	t.Helper()
	r := &run{dir: t.TempDir(), platform: f}
	c := f.config()
	c.Progress = func(step string) { r.steps = append(r.steps, step) }
	for _, m := range mutate {
		m(&c)
	}
	r.record, r.err = Onboard(context.Background(), c, testOwner, r.dir, func(rec Record) error {
		raw, err := json.Marshal(rec)
		if err != nil {
			return err
		}
		var copied Record
		if err := json.Unmarshal(raw, &copied); err != nil {
			return err
		}
		r.journal = append(r.journal, copied)
		return nil
	})
	return r
}

func (r *run) last() Record { return r.journal[len(r.journal)-1] }

func noSecret(t *testing.T, what string, value any) {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "s3cret") {
		t.Fatalf("%s carries a secret: %s", what, raw)
	}
}

func readKey(t *testing.T, dir, name string) map[string]string {
	t.Helper()
	path := KeyFile(dir, name)
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v, mode %v", name, err, info)
		}
	}
	raw, err := repofiles.Read(t, path)
	if err != nil {
		t.Fatal(err)
	}
	var key map[string]string
	if err := json.Unmarshal(raw, &key); err != nil || len(key) != 2 || key["id"] == "" || key["secret"] == "" {
		t.Fatalf("%s holds %v, %v", name, key, err)
	}
	return key
}

func TestUnitOnboardingCreatesTheOrganizationsAndMintsEveryKey(t *testing.T) {
	f := newFake(t)
	if err := WaitReady(context.Background(), f.config(), time.Now().Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	r := onboardRun(t, f)
	if r.err != nil {
		t.Fatal(r.err)
	}
	rec := r.record
	slug, other := OrganizationSlug(testOwner), OtherOrganizationSlug(testOwner)
	if rec.Status != StatusOnboarded || len(rec.Organizations) != 2 || rec.Organizations[0].Slug != slug ||
		rec.Organizations[1].Slug != other || rec.RootSpaceID != runSpaceParent || rec.RunSpaceID != testOwner {
		t.Fatalf("record = %+v", rec)
	}
	if got := rec.Organizations[1].Accounts[0].Slug; got != OtherOrgAccount {
		t.Fatalf("other organization's account = %s", got)
	}
	var statuses []string
	for _, j := range r.journal {
		if !slices.Contains(statuses, j.Status) {
			statuses = append(statuses, j.Status)
		}
	}
	if !slices.Equal(statuses, []string{StatusCreating, StatusCreated, StatusOnboarded}) {
		t.Fatalf("journaled statuses = %v", statuses)
	}
	if last, _ := json.Marshal(r.last()); string(last) != mustJSON(t, rec) {
		t.Fatalf("last journaled %s, returned %s", last, mustJSON(t, rec))
	}

	// Each key is in its account, bound as its tenant needs.
	bindings := map[string]string{}
	for name, want := range map[string]struct{ account, role, space string }{
		WorkerPoolController: {AccountSlug, "worker-pool-controller", runSpaceParent},
		AccountAdmin:         {AccountSlug, "space-admin", runSpaceParent},
		NoRole:               {AccountSlug, "", ""},
		OtherAccount:         {OtherAccountSlug, "space-admin", OtherAccountSlug},
		OtherOrg:             {OtherOrgAccount, "space-admin", OtherOrgAccount},
	} {
		key := readKey(t, r.dir, name)
		k := f.keys[key["id"]]
		if k == nil || k.account != f.accounts[want.account].id || key["secret"] != "iwk_key-s3cret-"+key["id"] {
			t.Fatalf("%s key = %+v", name, k)
		}
		bound, _ := json.Marshal(k.body["roleBindings"])
		bindings[name] = string(bound)
		if want.role == "" && k.body["roleBindings"] != nil {
			t.Fatalf("%s is bound: %s", name, bound)
		}
		if want.role != "" && string(bound) != `[{"roleID":"`+want.role+`","spaceID":"`+want.space+`"}]` {
			t.Fatalf("%s bindings = %s", name, bound)
		}
	}
	if f.accounts[OtherAccountSlug].org != slug || f.accounts[OtherOrgAccount].org != other {
		t.Fatal("an account is in the wrong organization")
	}
	space := f.spaces[f.accounts[AccountSlug].id+"/"+testOwner]
	if space == nil || space.parent != runSpaceParent || space.inherit {
		t.Fatalf("run space = %+v", space)
	}

	// Every write to the platform carries its Origin, and every POST to its
	// API an idempotency key; no secret is journaled or reported.
	for _, req := range f.requests {
		if req.host == "platform" && req.method != http.MethodGet && req.origin != f.platform.URL {
			t.Fatalf("%s %s without the platform's Origin", req.method, req.path)
		}
		if req.host == "platform" && req.method == http.MethodPost && strings.HasPrefix(req.path, "/api/v1/") && req.idempotency == "" {
			t.Fatalf("%s %s without an idempotency key", req.method, req.path)
		}
	}
	noSecret(t, "the journal", r.journal)
	noSecret(t, "the steps", r.steps)
	if !slices.Equal(r.steps[:2], []string{"operator token", "organization create"}) || !slices.Contains(r.steps, "account claim") ||
		r.steps[len(r.steps)-1] != OtherOrg+" key" {
		t.Fatalf("steps = %v", r.steps)
	}
	// The sign-in round-tripped the platform's PKCE request untouched.
	if f.authorize.Get("code_challenge") != "challenge" {
		t.Fatalf("authorize = %v", f.authorize)
	}

	offboarded, err := Offboard(context.Background(), f.config(), rec)
	if err != nil {
		t.Fatal(err)
	}
	if len(f.orgs) != 0 || len(f.keys) != 0 || len(offboarded.Absent) != 8 ||
		!slices.Contains(offboarded.Absent, "space "+testOwner) || offboarded.Absent[7] != "organization "+other {
		t.Fatalf("offboarded %v, left %d organizations and %d keys", offboarded.Absent, len(f.orgs), len(f.keys))
	}
	// A repeated offboarding finds the organizations already gone.
	again, err := Offboard(context.Background(), f.config(), rec)
	if err != nil || !slices.Equal(again.Absent, []string{"organization " + slug, "organization " + other}) {
		t.Fatalf("repeated offboarding = %v, %v", again, err)
	}
}

func TestUnitOnboardingGrantsThePrivateWorkersLimitToTheLabOrganizationOnly(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	// Four attached pools of one slot each ask for 4.
	r := onboardRun(t, f, func(c *Config) { c.PrivateWorkers = 4 })
	if r.err != nil {
		t.Fatal(r.err)
	}
	slug, other, business := OrganizationSlug(testOwner), OtherOrganizationSlug(testOwner), BusinessOrganizationSlug(testOwner)
	want := []string{
		"PUT /operator/v1/organizations/" + slug + "/tier", "PUT /operator/v1/billing",
		"PUT /operator/v1/organizations/" + slug + "/grants/limits/private-workers",
		"PUT /operator/v1/organizations/" + other + "/tier", "PUT /operator/v1/billing",
		"PUT /operator/v1/organizations/" + business + "/tier", "PUT /operator/v1/billing",
	}
	if got := f.operatorCalls(); !slices.Equal(got, want) {
		t.Fatalf("operator calls = %v; want %v", got, want)
	}
	if f.orgs[slug].tier != EntitledTier || f.orgs[slug].limits[PrivateWorkersLimit] != 4 || !f.billing ||
		f.orgs[other].tier != EntitledTier || len(f.orgs[other].limits) != 0 || f.orgs[business].tier != BusinessTier || len(f.orgs[business].limits) != 0 {
		t.Fatalf("primary %+v, other %+v, business %+v, billing %t", f.orgs[slug], f.orgs[other], f.orgs[business], f.billing)
	}
	if got := mustJSON(t, r.record.Organizations[0].Entitlement); got != `{"limit":"private-workers","granted":4,"tier":"Enterprise","billing":true}` {
		t.Errorf("the primary organization's entitlement = %s", got)
	}
	if got := mustJSON(t, r.record.Organizations[1].Entitlement); got != `{"tier":"Enterprise","billing":true}` {
		t.Errorf("the other organization's entitlement = %s", got)
	}
	if len(r.record.Organizations) != 3 || r.record.Organizations[2].Slug != business || r.record.Organizations[2].Accounts[0].Slug != BusinessAccount ||
		r.record.Organizations[2].Accounts[0].Keys[BusinessAdmin] == "" {
		t.Fatalf("the record's organizations = %+v", r.record.Organizations)
	}
	if got := mustJSON(t, r.record.Organizations[2].Entitlement); got != `{"tier":"Business","billing":true}` {
		t.Errorf("the business organization's entitlement = %s", got)
	}
	if files := r.record.PlatformSection("aws", "https://platform.example.test", r.dir).KeyFiles; files[BusinessAdmin] != KeyFile(r.dir, BusinessAdmin) {
		t.Errorf("the platform section names the key files %v; want businessAdmin's", files)
	}
	if got := mustJSON(t, r.record.Evidence().Entitlements); !strings.Contains(got, `"limit":"private-workers"`) {
		t.Errorf("the evidence's entitlements = %s", got)
	}
	if last := mustJSON(t, r.last()); last != mustJSON(t, r.record) {
		t.Errorf("the journal ends %s", last)
	}
}

// TestUnitAnOrganizationOnboardedWithPrivateWorkersHoldsMultipleVCSIntegrationsAndTheGrant
// reads each organization's entitlement as the platform resolves it: the
// seeded tier's features and limits from the catalogue, each limit grant
// replacing the tier's value.
func TestUnitAnOrganizationOnboardedWithPrivateWorkersHoldsMultipleVCSIntegrationsAndTheGrant(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	r := onboardRun(t, f, func(c *Config) { c.PrivateWorkers = 4 })
	if r.err != nil {
		t.Fatal(r.err)
	}
	entitlement := func(slug string) catalogue.Tier {
		t.Helper()
		org := f.orgs[slug]
		tier, ok := catalogue.Seed(org.tier)
		if !ok {
			t.Fatalf("%s is on %q, no seeded tier", slug, org.tier)
		}
		for limit, value := range org.limits {
			tier.Limits[limit] = value
		}
		return tier
	}
	lab, other := entitlement(OrganizationSlug(testOwner)), entitlement(OtherOrganizationSlug(testOwner))
	for _, e := range []catalogue.Tier{lab, other} {
		if !slices.Contains(e.Features, "multiple-vcs-integrations") || !slices.Contains(e.Features, "vcs-integrations") {
			t.Errorf("%s holds %v; want multiple-vcs-integrations and vcs-integrations", e.Name, e.Features)
		}
	}
	if got, ok := lab.Limits[PrivateWorkersLimit]; !ok || got != 4 {
		t.Errorf("the primary organization's private-workers limit = %d, %t; want the grant of 4", got, ok)
	}
	// The Business tier's own limit is what the gherkin feature scenario of
	// the business organization's refusal counts to.
	if got, ok := entitlement(BusinessOrganizationSlug(testOwner)).Limits[PrivateWorkersLimit]; !ok || got != 3 {
		t.Errorf("the business organization's private-workers limit = %d, %t; want the Business tier's 3", got, ok)
	}
	if got, ok := other.Limits[PrivateWorkersLimit]; ok {
		t.Errorf("the other organization's private-workers limit = %d; want the tier's, none", got)
	}
}

func TestUnitOffboardingRevokesTheGrant(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	r := onboardRun(t, f, func(c *Config) { c.PrivateWorkers = 2 })
	if r.err != nil {
		t.Fatal(r.err)
	}
	slug := OrganizationSlug(testOwner)
	before := len(f.operatorCalls())
	done, err := Offboard(context.Background(), f.config(), r.record)
	if err != nil || !slices.Equal(done.Revoked, []string{PrivateWorkersLimit + " " + slug}) || len(f.orgs) != 0 {
		t.Fatalf("offboarded %+v, %v", done, err)
	}
	if !slices.Contains(done.Absent, "organization "+BusinessOrganizationSlug(testOwner)) {
		t.Errorf("offboarding read back %v; want the business organization absent", done.Absent)
	}
	calls := f.operatorCalls()[before:]
	if !slices.Equal(calls, []string{"DELETE /operator/v1/organizations/" + slug + "/grants/limits/private-workers"}) {
		t.Fatalf("offboarding's operator calls = %v", calls)
	}
	revoke, deleted := -1, -1
	for i, req := range f.requests {
		switch req.method + " " + req.path {
		case "DELETE /operator/v1/organizations/" + slug + "/grants/limits/private-workers":
			revoke = i
		case "DELETE /operator/v1/organizations/" + slug:
			deleted = i
		}
	}
	if revoke < 0 || deleted < revoke {
		t.Errorf("the grant was revoked at %d and its organization deleted at %d", revoke, deleted)
	}
	again, err := Offboard(context.Background(), f.config(), r.record)
	if err != nil || len(again.Revoked) != 0 {
		t.Errorf("a repeated offboarding revoked %v, %v", again.Revoked, err)
	}
	refused := newFake(t)
	kept := onboardRun(t, refused, func(c *Config) { c.PrivateWorkers = 2 })
	refused.fail["DELETE /operator/v1/organizations/"+slug+"/grants/limits/private-workers"] = http.StatusServiceUnavailable
	if _, err := Offboard(context.Background(), refused.config(), kept.record); err == nil ||
		!strings.Contains(err.Error(), "private-workers revoke") || refused.orgs[slug] == nil {
		t.Errorf("a refused revoke = %v", err)
	}
}

func TestUnitOnboardingWithoutAGrantCallsNoTierOrLimitOperation(t *testing.T) {
	t.Parallel()
	f := newFake(t)
	r := onboardRun(t, f)
	if r.err != nil {
		t.Fatal(r.err)
	}
	if got := f.operatorCalls(); len(got) != 0 {
		t.Fatalf("operator calls = %v", got)
	}
	for _, org := range r.record.Organizations {
		if org.Entitlement != nil {
			t.Errorf("%s records %+v", org.Slug, org.Entitlement)
		}
	}
	if e := r.record.Evidence(); e.Entitlements != nil || strings.Contains(mustJSON(t, e), "entitlements") {
		t.Errorf("the evidence = %s", mustJSON(t, e))
	}
	done, err := Offboard(context.Background(), f.config(), r.record)
	if err != nil || done.Revoked != nil || len(f.operatorCalls()) != 0 {
		t.Fatalf("offboarded %+v, %v, calls %v", done, err, f.operatorCalls())
	}
}

// A refused tier, billing or grant call stops onboarding naming its step,
// and the journal says how far the entitlement got.
func TestUnitARefusedEntitlementStepStopsOnboarding(t *testing.T) {
	t.Parallel()
	slug := OrganizationSlug(testOwner)
	for request, step := range map[string]string{
		"PUT /operator/v1/organizations/" + slug + "/tier":                          "organization tier set",
		"PUT /operator/v1/billing":                                                  "billing set",
		"PUT /operator/v1/organizations/" + slug + "/grants/limits/private-workers": "private-workers grant",
	} {
		f := newFake(t)
		f.fail[request] = http.StatusServiceUnavailable
		r := onboardRun(t, f, func(c *Config) { c.PrivateWorkers = 1 })
		if r.err == nil || !strings.Contains(r.err.Error(), step) {
			t.Errorf("%s: %v", request, r.err)
		}
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestUnitEachRefusedStepNamesTheStepAndStatusButNoSecret(t *testing.T) {
	slug := OrganizationSlug(testOwner)
	for _, c := range []struct {
		step, request string
		status        int
	}{
		{"operator token", "POST /api/v1/auth/token", 401},
		{"organization create", "POST /operator/v1/organizations", 409},
		{"break-glass sign-in", "POST /admin-login/" + slug, 429},
		{"identity provider create", "POST /api/v1/oidc", 422},
		{"identity provider list", "GET /api/v1/organization/identity-providers", 503},
		{"viewer", "GET /api/v1/viewer", 401},
		{"member list", "GET /api/v1/organization/members", 403},
		{"account claim", "POST /api/v1/organization/accounts/" + AccountSlug + "/claim", 409},
		{"other account create", "POST /api/v1/organization/accounts", 409},
		{"account list", "GET /api/v1/auth/accounts", 500},
		{"account session", "POST /api/v1/auth/session/account", 403},
		{"account ID", "GET /api/v1/id", 403},
		{"space list", "GET /api/v1/spaces", 503},
		{"run space create", "POST /api/v1/spaces", 422},
		{WorkerPoolController + " key", "POST /api/v1/api-keys", 403},
	} {
		t.Run(c.step, func(t *testing.T) {
			f := newFake(t)
			f.fail[c.request] = c.status
			r := onboardRun(t, f, func(c *Config) { c.clock, _ = fakeClock(time.Millisecond) })
			var refused *Refused
			if !errors.As(r.err, &refused) || r.err.Error() != c.step+" answered "+strconv.Itoa(c.status) {
				t.Fatalf("err = %v", r.err)
			}
			noSecret(t, "the error", r.err.Error())
			noSecret(t, "the journal", r.journal)
		})
	}
}

func TestUnitAnAccountIDOtherThanTheSwitchedAccountsIsRefused(t *testing.T) {
	for _, answered := range []string{"01JACC0VNTS000000000000001", "not-a-ulid"} {
		t.Run(answered, func(t *testing.T) {
			f := newFake(t)
			f.accountID = answered
			r := onboardRun(t, f)
			if r.err == nil || r.err.Error() != "account ID failed" || len(f.keys) != 0 {
				t.Fatalf("err = %v, keys = %d", r.err, len(f.keys))
			}
		})
	}
}

func TestUnitAClaimNamesTheMemberTheViewerSignedInAs(t *testing.T) {
	for name, members := range map[string]string{
		"deactivated": `{"items":[{"id":"01JMEMBER00000000000000000","login":"oidc::test-user","status":"DEACTIVATED"}]}`,
		"absent":      `{"items":[]}`,
		"twice": `{"items":[{"id":"01JMEMBER00000000000000000","login":"oidc::test-user","status":"ACTIVE"},` +
			`{"id":"01JMEMBER00000000000000001","login":"oidc::test-user","status":"ACTIVE"}]}`,
		"not a ULID": `{"items":[{"id":"member","login":"oidc::test-user","status":"ACTIVE"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			b := cannedBrowser(t, map[string]string{
				"/api/v1/viewer":               `{"id":"oidc::test-user"}`,
				"/api/v1/organization/members": members,
			})
			if _, err := memberID(context.Background(), b); err == nil || err.Error() != "member list failed" {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

// cannedBrowser is a browser whose every GET answers the JSON body its
// path maps to.
func cannedBrowser(t *testing.T, bodies map[string]string) *browser {
	t.Helper()
	c := Config{Platform: Platform{PublicURL: "https://platform.test"}, transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		body, ok := bodies[req.URL.Path]
		if !ok {
			return respond(http.StatusNotFound, ""), nil
		}
		return respond(http.StatusOK, body), nil
	})}
	return c.browser()
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func respond(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}},
		Body: io.NopCloser(strings.NewReader(body)),
	}
}

// fakeClock advances step at every reading and never sleeps.
func fakeClock(step time.Duration) (clock, *int) {
	now := time.Unix(0, 0)
	sleeps := 0
	return clock{
		now: func() time.Time {
			now = now.Add(step)
			return now
		},
		sleep: func(context.Context, time.Duration) error {
			sleeps++
			return nil
		},
	}, &sleeps
}

func sequence(t *testing.T, sent *int, answers ...any) roundTrip {
	t.Helper()
	return func(req *http.Request) (*http.Response, error) {
		*sent++
		a := answers[min(*sent, len(answers))-1]
		if trace := httptrace.ContextClientTrace(req.Context()); trace != nil && a != any(unresolved) && a != any(refusedErr) {
			trace.GotConn(httptrace.GotConnInfo{})
		}
		if err, ok := a.(error); ok {
			return nil, err
		}
		return respond(a.(int), "{}"), nil
	}
}

var (
	reset      = &net.OpError{Op: "read", Net: "tcp", Err: os.NewSyscallError("read", syscall.ECONNRESET)}
	refusedErr = &net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}
	unresolved = &net.DNSError{Err: "no such host", Name: "platform.test", IsNotFound: true}
)

func TestUnitADroppedReadIsSentAgainAndADroppedWriteIsNot(t *testing.T) {
	read := func(b *browser) error {
		_, err := b.call("identity provider list", func() (*http.Response, error) {
			return b.api.OrganizationIdentityProviders(context.Background())
		}, http.StatusOK)
		return err
	}
	for _, c := range []struct {
		name    string
		answers []any
		send    func(*browser) error
		sent    int
		err     string
	}{
		{"a read answered on its second attempt", []any{reset, 200}, read, 2, ""},
		{"a read that never answers", []any{reset}, read, readAttempts, "identity provider list failed (connection reset)"},
		{"a write", []any{reset, 200}, func(b *browser) error {
			_, err := b.call("account claim", func() (*http.Response, error) {
				return b.api.OrganizationAccountClaim(context.Background(), AccountSlug, nil, api.OrganizationAccountClaimRequest{Admin: "x"})
			}, http.StatusOK)
			return err
		}, 1, "account claim failed (connection reset)"},
	} {
		t.Run(c.name, func(t *testing.T) {
			sent := 0
			clk, _ := fakeClock(time.Millisecond)
			cfg := Config{Platform: Platform{PublicURL: "https://platform.test"}, transport: sequence(t, &sent, c.answers...), clock: clk}
			err := c.send(cfg.browser())
			if sent != c.sent || (c.err == "" && err != nil) || (c.err != "" && (err == nil || err.Error() != c.err)) {
				t.Fatalf("sent %d, err %v", sent, err)
			}
		})
	}
}

func TestUnitAnAnswerAnotherAttemptCanChangeIsAskedForAgain(t *testing.T) {
	read := func(b *browser) error {
		_, err := b.call("identity provider list", func() (*http.Response, error) {
			return b.api.OrganizationIdentityProviders(context.Background())
		}, http.StatusOK)
		return err
	}
	keyed := func(b *browser) error {
		_, err := b.call("identity provider create", func() (*http.Response, error) {
			return b.api.OidcCreate(context.Background(), nil, api.OidcCreateRequest{})
		}, http.StatusOK)
		return err
	}
	form := func(b *browser) error {
		_, err := b.postForm(context.Background(), "identity provider password", "https://platform.test/login", nil, http.StatusOK)
		return err
	}
	for _, c := range []struct {
		name    string
		answers []any
		send    func(*browser) error
		sent    int
		passed  bool
	}{
		{"a read a gateway failed", []any{503, 200}, read, 2, true},
		{"a read a gateway keeps failing", []any{504}, read, readAttempts, false},
		{"a read that is absent", []any{404, 200}, read, 1, false},
		{"a read the server failed", []any{500, 200}, read, 1, false},
		{"a keyed write a gateway failed", []any{502, 200}, keyed, 2, true},
		{"a write without a key a gateway failed", []any{502, 200}, form, 1, false},
		{"a write the rate limit refused", []any{429, 200}, form, 2, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			sent := 0
			clk, sleeps := fakeClock(time.Millisecond)
			cfg := Config{Platform: Platform{PublicURL: "https://platform.test"}, transport: sequence(t, &sent, c.answers...), clock: clk}
			if err := c.send(cfg.browser()); (err == nil) != c.passed || sent != c.sent || *sleeps != sent-1 {
				t.Errorf("sent %d, slept %d: %v", sent, *sleeps, err)
			}
		})
	}
}

func TestUnitARetryAfterIsHonouredUpToItsCap(t *testing.T) {
	for value, want := range map[string]time.Duration{"7": 7 * time.Second, "900": longestAsked, "": 0, "-1": 0, "soon": 0} {
		if got := asked(http.Header{"Retry-After": {value}}); got != want {
			t.Errorf("Retry-After %q waits %s, want %s", value, got, want)
		}
	}
}

func TestUnitARequestThatWasNeverSentIsSentAgainUntilTheHostnameSettles(t *testing.T) {
	create := func(b *browser) error {
		_, err := b.call("identity provider create", func() (*http.Response, error) {
			return b.api.OidcCreate(context.Background(), nil, api.OidcCreateRequest{})
		}, http.StatusCreated)
		return err
	}
	sent := 0
	clk, _ := fakeClock(time.Millisecond)
	c := Config{Platform: Platform{PublicURL: "https://platform.test"}, transport: sequence(t, &sent, unresolved, refusedErr, 201), clock: clk}
	if err := create(c.browser()); err != nil || sent != 3 {
		t.Fatalf("sent %d, err %v", sent, err)
	}
	// The clock advances 100 seconds per reading, so the window admits one
	// send per 100 seconds of it and no more.
	sent = 0
	clk, sleeps := fakeClock(100 * time.Second)
	c = Config{Platform: Platform{PublicURL: "https://platform.test"}, transport: sequence(t, &sent, unresolved), clock: clk}
	err := create(c.browser())
	if err == nil || err.Error() != "identity provider create failed (unresolved)" || sent != int(unsentWindow/(100*time.Second))+1 ||
		*sleeps != sent-1 {
		t.Fatalf("sent %d, slept %d, err %v", sent, *sleeps, err)
	}
}

func TestUnitASecondClaimIsRefused(t *testing.T) {
	f := newFake(t)
	f.preclaimed = true
	r := onboardRun(t, f)
	if r.err == nil || r.err.Error() != "account claim answered 409" {
		t.Fatalf("err = %v", r.err)
	}
}

func TestUnitTheIdentityProviderMustAcceptTheUserAndReturnToTheCallback(t *testing.T) {
	for _, c := range []struct {
		name   string
		mutate func(*fake, *Config)
		err    string
	}{
		{"a wrong password", func(_ *fake, c *Config) { c.Secrets.UserPassword = "wrong" }, "identity provider password answered 200"},
		{"no form", func(f *fake, _ *Config) { f.noForm = true }, "identity provider sign-in form failed"},
		{"another callback", func(f *fake, _ *Config) { f.callback = "https://evil.example/auth/oidc/callback" }, "identity provider return failed"},
		{
			"a callback that sets no session", func(f *fake, _ *Config) { f.fail["GET /auth/oidc/callback"] = http.StatusFound },
			"sign-in session failed",
		},
		{"the provider on the platform's host", func(f *fake, c *Config) { c.Platform.PublicURL = f.provider.URL }, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFake(t)
			r := onboardRun(t, f, func(cfg *Config) { c.mutate(f, cfg) })
			if c.err != "" && (r.err == nil || r.err.Error() != c.err) {
				t.Fatalf("err = %v", r.err)
			}
			if c.err == "" && r.err == nil {
				t.Fatal("onboarded through a platform that is its own identity provider")
			}
			noSecret(t, "the error", r.err.Error())
		})
	}
}

func TestUnitAnUntrustedOrUnreadyPlatformIsRefused(t *testing.T) {
	f := newFake(t)
	r := onboardRun(t, f, func(c *Config) { c.RootCAs = nil })
	if r.err == nil || r.err.Error() != "operator token failed (untrusted certificate)" {
		t.Fatalf("err = %v", r.err)
	}
	closed := f.config()
	closed.Platform.PublicURL = "https://127.0.0.1:1"
	if err := WaitReady(context.Background(), closed, time.Now()); err == nil || err.Error() != "platform readiness failed" {
		t.Fatalf("err = %v", err)
	}
	unready := f.config()
	unready.clock, _ = fakeClock(time.Second)
	f.fail["GET /.well-known/openid-configuration"] = http.StatusServiceUnavailable
	if err := WaitReady(context.Background(), unready, time.Unix(30, 0)); err == nil {
		t.Fatal("an unready platform read as ready")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := WaitReady(ctx, f.config(), time.Now().Add(time.Hour)); err == nil {
		t.Fatal("a cancelled wait read as ready")
	}
}

// An issuer names Dex by a host only the services' network resolves, at
// its root or below a path; Dial reaches that host from outside, and TLS
// still verifies the issuer's name.
func TestUnitDialReachesAnIssuerAtItsRootOrBelowAPathByItsOwnName(t *testing.T) {
	f := newFake(t)
	nested := tlsServer(t, http.StripPrefix("/dex", f.providerRoutes()))
	for name, issuer := range map[string]string{"root": f.provider.Listener.Addr().String(), "path": nested.Listener.Addr().String()} {
		t.Run(name, func(t *testing.T) {
			_, port, err := net.SplitHostPort(issuer)
			if err != nil {
				t.Fatal(err)
			}
			c := f.config()
			c.RootCAs.AddCert(nested.Certificate())
			// httptest's certificate names example.com, which the test never
			// resolves: Dial is the only way to it.
			c.Platform.Issuer = "https://example.com:" + port
			if name == "path" {
				c.Platform.Issuer += "/dex/"
			}
			var dialed []string
			c.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
				dialed = append(dialed, address)
				if address == "example.com:"+port {
					address = issuer
				}
				return (&net.Dialer{}).DialContext(ctx, network, address)
			}
			if err := WaitReady(context.Background(), c, time.Now().Add(5*time.Second)); err != nil {
				t.Fatal(err)
			}
			if !slices.Contains(dialed, "example.com:"+port) {
				t.Fatalf("dialed %v", dialed)
			}
			c.Platform.Issuer = strings.Replace(c.Platform.Issuer, "example.com", "localhost", 1)
			if err := WaitReady(context.Background(), c, time.Now()); err == nil {
				t.Fatal("an issuer the certificate does not name read as ready")
			}
		})
	}
}

func TestUnitAFailedOffboardingDeletionIsRefused(t *testing.T) {
	f := newFake(t)
	r := onboardRun(t, f)
	if r.err != nil {
		t.Fatal(r.err)
	}
	f.fail["DELETE /operator/v1/organizations/"+OrganizationSlug(testOwner)] = http.StatusServiceUnavailable
	if _, err := Offboard(context.Background(), f.config(), r.record); err == nil || err.Error() != "organization delete answered 503" {
		t.Fatalf("err = %v", err)
	}
	delete(f.fail, "DELETE /operator/v1/organizations/"+OrganizationSlug(testOwner))
	f.fail["GET /operator/v1/organizations/"+OrganizationSlug(testOwner)] = http.StatusOK
	if _, err := Offboard(context.Background(), f.config(), r.record); err == nil {
		t.Fatal("an organization still read back passed")
	}
}

func TestUnitTheOrganizationIsDerivedFromTheOwner(t *testing.T) {
	slug := OrganizationSlug(testOwner)
	if !regexp.MustCompile(`^iwlab-[0-9a-f]{10}$`).MatchString(slug) || slug != OrganizationSlug(testOwner) ||
		OrganizationSlug("iw-lab-other") == slug || OtherOrganizationSlug(testOwner) != slug+"-other" {
		t.Fatalf("slug = %s", slug)
	}
}

func TestUnitOffboardingAfterAHalfFinishedOnboardingSkipsWhatTheRecordLacks(t *testing.T) {
	for _, c := range []struct {
		request string
		absent  int
	}{
		// Before the provider is enabled, only the organization goes.
		{"GET /api/v1/organization/identity-providers", 1},
		{"GET /api/v1/organization/members", 1},
		{"POST /api/v1/spaces", 1},
		{"POST /api/v1/api-keys", 2},
		{"POST /operator/v1/organizations", 1},
	} {
		t.Run(c.request, func(t *testing.T) {
			f := newFake(t)
			f.fail[c.request] = http.StatusServiceUnavailable
			r := onboardRun(t, f)
			if r.err == nil {
				t.Fatal("onboarded")
			}
			delete(f.fail, c.request)
			done, err := Offboard(context.Background(), f.config(), r.last())
			if err != nil || len(f.orgs) != 0 || len(done.Absent) != c.absent {
				t.Fatalf("offboarded %v, %v; left %d organizations", done.Absent, err, len(f.orgs))
			}
		})
	}
	t.Run("the second organization", func(t *testing.T) {
		f := newFake(t)
		f.fail["POST /admin-login/"+OtherOrganizationSlug(testOwner)] = http.StatusTooManyRequests
		r := onboardRun(t, f)
		if r.err == nil || len(r.last().Organizations) != 2 {
			t.Fatalf("err = %v", r.err)
		}
		delete(f.fail, "POST /admin-login/"+OtherOrganizationSlug(testOwner))
		done, err := Offboard(context.Background(), f.config(), r.last())
		if err != nil || len(f.orgs) != 0 || len(f.keys) != 0 || len(done.Absent) != 7 {
			t.Fatalf("offboarded %v, %v", done.Absent, err)
		}
	})
}

func TestUnitARunSpaceThatStillHoldsEntitiesFailsOffboarding(t *testing.T) {
	f := newFake(t)
	r := onboardRun(t, f)
	if r.err != nil {
		t.Fatal(r.err)
	}
	f.spaces[f.accounts[AccountSlug].id+"/"+testOwner].entities = 1
	if _, err := Offboard(context.Background(), f.config(), r.record); err == nil || err.Error() != "run space delete answered 409" {
		t.Fatalf("err = %v", err)
	}
	if len(f.orgs) != 2 {
		t.Fatal("an organization was deleted while its run space held entities")
	}
	f.spaces[f.accounts[AccountSlug].id+"/"+testOwner].entities = 0
	f.fail["GET /api/v1/api-keys/"+r.record.Organizations[0].Accounts[0].Keys[AccountAdmin]] = http.StatusOK
	if _, err := Offboard(context.Background(), f.config(), r.record); err == nil || err.Error() != AccountAdmin+" key readback answered 200" {
		t.Fatalf("err = %v", err)
	}
}

func TestUnitOffboardingRefusesWhatItCannotSignInOrSwitchTo(t *testing.T) {
	for _, request := range []string{"POST /api/v1/auth/token", "GET /auth/login/", "POST /api/v1/auth/session/account", "GET /operator/v1/organizations/"} {
		t.Run(request, func(t *testing.T) {
			f := newFake(t)
			r := onboardRun(t, f)
			if r.err != nil {
				t.Fatal(r.err)
			}
			org := r.record.Organizations[0]
			path := request
			switch {
			case strings.HasSuffix(request, "/auth/login/"):
				path += org.Slug + "/" + org.Provider
			case strings.HasSuffix(request, "/organizations/"):
				path += org.Slug
			}
			f.fail[path] = http.StatusServiceUnavailable
			if _, err := Offboard(context.Background(), f.config(), r.record); err == nil {
				t.Fatal("offboarded")
			}
		})
	}
}

func TestUnitTheEvidenceAndPlatformSectionNameNoSecret(t *testing.T) {
	f := newFake(t)
	r := onboardRun(t, f)
	if r.err != nil {
		t.Fatal(r.err)
	}
	e := r.record.Evidence()
	if e.Organization != OrganizationSlug(testOwner) || e.OrganizationID != f.orgs[e.Organization].id ||
		e.Account != AccountSlug || e.AccountID != f.accounts[AccountSlug].id || e.RootSpaceID != runSpaceParent ||
		e.RunSpaceID != testOwner {
		t.Fatalf("evidence = %+v", e)
	}
	run := t.TempDir()
	if err := evidence.Publish(run, EvidenceFile, e, &evidence.Redactor{}); err != nil {
		t.Fatal(err)
	}
	raw, err := repofiles.Read(t, filepath.Join(run, evidence.Directory, EvidenceFile))
	if err != nil {
		t.Fatal(err)
	}
	var published map[string]string
	if err := json.Unmarshal(raw, &published); err != nil || len(published) != 6 || published["runSpaceId"] != testOwner {
		t.Fatalf("published %s, %v", raw, err)
	}
	noSecret(t, "the evidence", published)
	if !reflect.DeepEqual((Record{}).Evidence(), Evidence{}) {
		t.Fatal("an empty record has evidence")
	}

	keys := filepath.Join(t.TempDir(), "onboarding")
	section := r.record.PlatformSection("aws", "https://aws.platform.example.test", keys)
	if section.RunSpace != testOwner || section.Organization != e.Organization || section.Account != AccountSlug ||
		section.KeyFiles[WorkerPoolController] != filepath.Join(keys, "workerPoolController.json") ||
		section.KeyFiles[NoRole] != filepath.Join(keys, "noRole.json") || len(section.KeyFiles) != 5 {
		t.Fatalf("section = %+v", section)
	}
	m := deployment.Manifest{Platform: &section}
	if m.Platform.KeyFiles[AccountAdmin] != KeyFile(keys, AccountAdmin) {
		t.Fatalf("manifest platform = %+v", m.Platform)
	}
}

func TestUnitAKeyFileIsNeverReplaced(t *testing.T) {
	f := newFake(t)
	dir := t.TempDir()
	if err := os.WriteFile(KeyFile(dir, WorkerPoolController), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Onboard(context.Background(), f.config(), testOwner, dir, nil)
	if !errors.Is(err, ErrKeyFile) || strings.Contains(err.Error(), "s3cret") {
		t.Fatalf("err = %v", err)
	}
}

func TestUnitAJournalThatCannotBeWrittenStopsOnboarding(t *testing.T) {
	f := newFake(t)
	for after := 0; ; after++ {
		calls := 0
		_, err := Onboard(context.Background(), f.config(), testOwner, t.TempDir(), func(Record) error {
			calls++
			if calls > after {
				return errJournal
			}
			return nil
		})
		f.reset()
		if err == nil {
			if calls != after || after < 10 {
				t.Fatalf("onboarded after %d of %d records", after, calls)
			}
			return
		}
		if !errors.Is(err, errJournal) {
			t.Fatalf("after %d records: err = %v", after, err)
		}
	}
}

var errJournal = errors.New("journal full")

// reset forgets every organization, account and key.
func (f *fake) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.orgs, f.accounts, f.keys, f.spaces = map[string]*fakeOrg{}, map[string]*fakeAccount{}, map[string]*fakeKey{}, map[string]*fakeSpace{}
}

func TestUnitTransportFailuresAreNamedByKind(t *testing.T) {
	for want, err := range map[string]error{
		"unresolved":         unresolved,
		"connection refused": refusedErr,
		"connection reset":   reset,
		"timeout":            &net.OpError{Op: "read", Err: timeoutErr{}},
		"transport":          errors.New("http2: something"),
	} {
		if got := cause(err); got != want {
			t.Errorf("cause(%v) = %s, want %s", err, got, want)
		}
	}
	if (&Refused{Step: "x"}).Error() != "x failed" {
		t.Fatal("a bare refusal")
	}
}

type timeoutErr struct{}

func (timeoutErr) Error() string   { return "i/o timeout" }
func (timeoutErr) Timeout() bool   { return true }
func (timeoutErr) Temporary() bool { return true }

func TestUnitAnAnswerThatIsNotJSONIsRefused(t *testing.T) {
	b := cannedBrowser(t, map[string]string{"/api/v1/viewer": "not json"})
	if _, err := memberID(context.Background(), b); err == nil || err.Error() != "viewer answered 200" {
		t.Fatalf("err = %v", err)
	}
	html := answer{status: 200, header: http.Header{"Content-Type": {"text/html"}}, body: []byte("{}")}
	if err := html.decode("x", new(map[string]any)); err == nil {
		t.Fatal("decoded HTML")
	}
}

func TestUnitThePasswordFormIsTheFirstForm(t *testing.T) {
	for page, ok := range map[string]bool{
		`<form action="/a"><input name="login"><input name="password"></form>`:                                   true,
		`<form action="/a"><input name="login"></form><form><input name="password"></form>`:                      false,
		`<p><input name="login"><input name="password"></p>`:                                                     false,
		`<form action="/a"><input name="login" value="x"><input name="password"/><input value="unnamed"></form>`: true,
	} {
		if _, _, got := passwordForm([]byte(page)); got != ok {
			t.Errorf("%s: %v", page, got)
		}
	}
}

// The organization's slug is iwlab- and the owner's short ID, as every
// earlier run created it, so offboarding still finds it.
func TestUnitOrganizationSlugIsTheOwnersShortID(t *testing.T) {
	if got := OrganizationSlug(testOwner); got != "iwlab-4f27ed7b8e" {
		t.Errorf("OrganizationSlug = %q, want iwlab-4f27ed7b8e", got)
	}
}

// A resolver may cache the platform's name as absent for up to the zone's
// negative TTL, 900 seconds on Route 53, before the record it now has.
// Readiness keeps asking until its own deadline, and passes only once the
// platform's and the issuer's discovery documents both answer.
func TestUnitWaitReadyOutlastsACachedAbsentName(t *testing.T) {
	const absent = 930 * time.Second
	start := time.Unix(0, 0)
	for _, c := range []struct {
		name     string
		deadline time.Duration
		issuer   int
		ready    bool
	}{
		{"the name resolves inside the bound", absent + readyInterval, http.StatusOK, true},
		{"the name never resolves inside the bound", absent - readyInterval, http.StatusOK, false},
		{"the issuer never answers", 2 * absent, http.StatusServiceUnavailable, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			now := start
			var asked []string
			cfg := Config{
				Platform: Platform{PublicURL: "https://platform.test", Issuer: "https://issuer.test/"},
				clock: clock{
					now: func() time.Time { return now },
					sleep: func(_ context.Context, d time.Duration) error {
						now = now.Add(d)
						return nil
					},
				},
				transport: roundTrip(func(req *http.Request) (*http.Response, error) {
					asked = append(asked, req.URL.String())
					switch {
					case now.Sub(start) < absent:
						return nil, unresolved
					case req.URL.Host == "issuer.test":
						return respond(c.issuer, "{}"), nil
					}
					return respond(http.StatusOK, "{}"), nil
				}),
			}
			err := WaitReady(context.Background(), cfg, start.Add(c.deadline))
			if (err == nil) != c.ready {
				t.Fatalf("WaitReady = %v after %s", err, now.Sub(start))
			}
			if err != nil && err.Error() != "platform readiness failed" {
				t.Errorf("err = %v", err)
			}
			platform, issuer := "https://platform.test/.well-known/openid-configuration", "https://issuer.test/.well-known/openid-configuration"
			if c.ready && (!slices.Contains(asked, platform) || !slices.Contains(asked, issuer) || asked[len(asked)-1] != issuer) {
				t.Errorf("asked %v, want the platform's and then the issuer's discovery document", asked)
			}
			if !c.ready && now.Sub(start) < c.deadline {
				t.Errorf("gave up after %s, before the deadline %s", now.Sub(start), c.deadline)
			}
		})
	}
}

// A load balancer that has just taken up its certificate answers some
// connections and resets others. Readiness passes only after both documents
// have answered for the whole of Steady, each time on a connection of its own.
func TestUnitWaitReadyWaitsUntilThePlatformAnswersSteadily(t *testing.T) {
	const steady = time.Minute
	start := time.Unix(0, 0)
	for _, c := range []struct {
		name string
		// fails reports whether a request fails so long after the start.
		fails func(after time.Duration, host string) bool
		// ready is how long after the start readiness passes; zero is never.
		ready time.Duration
	}{
		{"always answers", func(time.Duration, string) bool { return false }, steady},
		{"answers once, then resets", func(after time.Duration, _ string) bool { return after == 10*time.Second }, 15*time.Second + steady},
		{"the issuer resets", func(after time.Duration, host string) bool { return after == 30*time.Second && host == "issuer.test" }, 35*time.Second + steady},
		{"keeps resetting", func(after time.Duration, _ string) bool { return after%(30*time.Second) == 0 }, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			now := start
			cfg := Config{
				Platform: Platform{PublicURL: "https://platform.test", Issuer: "https://issuer.test"}, Steady: steady,
				clock: clock{
					now:   func() time.Time { return now },
					sleep: func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil },
				},
				transport: roundTrip(func(req *http.Request) (*http.Response, error) {
					// A read is sent three times, a second or two apart, so a
					// failure lasts for the interval it began in.
					if c.fails(now.Sub(start).Truncate(readyInterval), req.URL.Host) {
						return nil, reset
					}
					return respond(http.StatusOK, "{}"), nil
				}),
			}
			err := WaitReady(context.Background(), cfg, start.Add(10*time.Minute))
			if (err == nil) != (c.ready > 0) {
				t.Fatalf("WaitReady = %v after %s", err, now.Sub(start))
			}
			if late := now.Sub(start) - c.ready; c.ready > 0 && (late < 0 || late > readyInterval) {
				t.Errorf("ready after %s, want %s", now.Sub(start), c.ready)
			}
		})
	}
}

func TestUnitWaitReadyOpensAConnectionForEveryAnswer(t *testing.T) {
	f := newFake(t)
	c := f.config()
	var opened atomic.Int32
	c.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		opened.Add(1)
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	c.Steady = 3 * readyInterval
	now := time.Now()
	c.clock = clock{now: func() time.Time { return now }, sleep: func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil }}
	if err := WaitReady(context.Background(), c, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if opened.Load() != 8 {
		t.Errorf("%d connections for four answers of two documents", opened.Load())
	}
}

// A connection that ends before it is set up carried no request, so even a
// write is sent again; one the certificate fails is refused at once.
func TestUnitAWriteWhoseConnectionWasNeverSetUpIsSentAgain(t *testing.T) {
	f := newFake(t)
	c := f.config()
	c.clock, _ = fakeClock(time.Millisecond)
	dials := 0
	c.Dial = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
		if dials++; err == nil && dials <= 2 {
			// The server's end closes during the TLS handshake.
			ours, theirs := net.Pipe()
			_, _ = conn.Close(), theirs.Close()
			return ours, nil
		}
		return conn, err
	}
	if _, err := operatorToken(context.Background(), c.browser(), c.Secrets); err != nil || dials != 3 {
		t.Errorf("after %d connections: %v", dials, err)
	}
}
