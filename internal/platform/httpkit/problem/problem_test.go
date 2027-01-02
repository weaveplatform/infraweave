package problem

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

func decode(t *testing.T, rec *httptest.ResponseRecorder) Problem {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != ContentType {
		t.Fatalf("Content-Type = %q", ct)
	}
	var p Problem
	if err := json.NewDecoder(rec.Body).Decode(&p); err != nil {
		t.Fatal(err)
	}
	if p.Status != rec.Code {
		t.Errorf("body status %d, status line %d", p.Status, rec.Code)
	}
	return p
}

func TestUnitResponseErrorNotImplemented(t *testing.T) {
	rec := httptest.NewRecorder()
	err := fmt.Errorf(
		"wrapped: %w",
		&NotImplementedError{OperationID: "stacks", Route: "GET /stacks"},
	)
	ResponseError(
		rec,
		httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/stacks", nil),
		err,
	)
	p := decode(t, rec)
	if rec.Code != http.StatusNotImplemented ||
		!reflect.DeepEqual(p, NotImplemented.New("stacks (GET /stacks) is not implemented yet")) ||
		p.Detail != "stacks (GET /stacks) is not implemented yet" {
		t.Errorf("got %d %+v", rec.Code, p)
	}
}

func TestUnitResponseErrorInternal(t *testing.T) {
	rec := httptest.NewRecorder()
	ResponseError(
		rec,
		httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil),
		errors.New("database password is hunter2"),
	)
	p := decode(t, rec)
	if rec.Code != http.StatusInternalServerError || strings.Contains(p.Detail, "hunter2") {
		t.Errorf("internal error leaked or wrong status: %d %+v", rec.Code, p)
	}
}

// TestUnitLoggedResponseError checks that the cause of a failure whose answer
// hides it is logged, and that an error the answer already names is not.
func TestUnitLoggedResponseError(t *testing.T) {
	for name, tt := range map[string]struct {
		err    error
		status int
		logged string
	}{
		"internal":    {errors.New("no such column"), http.StatusInternalServerError, "no such column"},
		"unavailable": {fmt.Errorf("dial db: %w", kernel.ErrUnavailable), http.StatusServiceUnavailable, "dial db"},
		"stale":       {fmt.Errorf("update: %w", kernel.ErrStale), http.StatusPreconditionFailed, ""},
	} {
		var log strings.Builder
		rec := httptest.NewRecorder()
		LoggedResponseError(slog.New(slog.NewTextHandler(&log, nil)))(
			rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil), tt.err)
		if rec.Code != tt.status {
			t.Errorf("%s: answered %d", name, rec.Code)
		}
		if tt.logged == "" && log.Len() != 0 || !strings.Contains(log.String(), tt.logged) {
			t.Errorf("%s: logged %q", name, log.String())
		}
	}
}

func TestUnitResponseErrorStale(t *testing.T) {
	rec := httptest.NewRecorder()
	ResponseError(
		rec,
		httptest.NewRequestWithContext(t.Context(), http.MethodPut, "/", nil),
		fmt.Errorf("update: %w", kernel.ErrStale),
	)
	if p := decode(t, rec); rec.Code != http.StatusPreconditionFailed ||
		p.Type != TypePrefix+PreconditionFailed.Slug {
		t.Errorf("got %d %+v", rec.Code, p)
	}
}

func TestUnitRequestError(t *testing.T) {
	rec := httptest.NewRecorder()
	RequestError(
		rec,
		httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil),
		errors.New("can't decode body"),
	)
	if p := decode(t, rec); rec.Code != http.StatusBadRequest || p.Detail != "can't decode body" {
		t.Errorf("got %d %+v", rec.Code, p)
	}
}

// TestUnitBodyPastTheBound checks that a body that ran past the server's
// bound answers 413 naming the bound, whether the generated handler or a
// control meets it, and that BodyError answers any other read failure 400.
func TestUnitBodyPastTheBound(t *testing.T) {
	past := fmt.Errorf("can't decode JSON body: %w", &http.MaxBytesError{Limit: 64})
	for name, answer := range map[string]func(http.ResponseWriter, error){
		"RequestError": func(w http.ResponseWriter, err error) {
			RequestError(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil),
				err)
		},
		"BodyError": BodyError,
	} {
		rec := httptest.NewRecorder()
		answer(rec, past)
		if p := decode(t, rec); rec.Code != http.StatusRequestEntityTooLarge ||
			p.Type != TypePrefix+PayloadTooLarge.Slug ||
			p.Detail != "A request body may carry at most 64 bytes." {
			t.Errorf("%s: %d %+v", name, rec.Code, p)
		}
	}
	rec := httptest.NewRecorder()
	BodyError(rec, errors.New("connection reset"))
	if p := decode(t, rec); rec.Code != http.StatusBadRequest ||
		p.Detail != "The request body could not be read." {
		t.Errorf("an unreadable body: %d %+v", rec.Code, p)
	}
}

func TestUnitResponseErrorProblem(t *testing.T) {
	rec := httptest.NewRecorder()
	err := fmt.Errorf("list: %w", InvalidCursor.Error("The cursor belongs to another list."))
	ResponseError(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil), err)
	p := decode(t, rec)
	if rec.Code != http.StatusBadRequest || p.Type != TypePrefix+"invalid-cursor" ||
		p.Title != "Invalid cursor" || p.Detail != "The cursor belongs to another list." {
		t.Errorf("got %d %+v", rec.Code, p)
	}
	if got := err.Error(); got != "list: Invalid cursor: The cursor belongs to another list." {
		t.Errorf("Error() = %q", got)
	}
}

func TestUnitResponseErrorSearch(t *testing.T) {
	rec := httptest.NewRecorder()
	err := fmt.Errorf(
		"search spaces: %w",
		&search.Invalid{Detail: "bad", Errors: []search.FieldError{
			{Pointer: "/predicates/0/field", Reason: search.ReasonUnknownField, Message: "no"},
		}},
	)
	ResponseError(rec, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/", nil), err)
	var p Problem
	if err := json.NewDecoder(rec.Body).Decode(&p); err != nil {
		t.Fatal(err)
	}
	want := []FieldError{{Pointer: "/predicates/0/field", Reason: "unknown-field", Message: "no"}}
	if rec.Code != http.StatusUnprocessableEntity || p.Type != TypePrefix+"validation-failed" ||
		p.Detail != "bad" || !reflect.DeepEqual(p.Errors, want) {
		t.Errorf("got %d %+v", rec.Code, p)
	}
}

// registryDiff names each difference between the declared types and the
// register's records: a slug only one side has, or a status or title that
// differs.
func registryDiff(types, records []Type) []string {
	declared := map[string]Type{}
	for _, t := range types {
		declared[t.Slug] = t
	}
	var out []string
	for _, r := range records {
		t, ok := declared[r.Slug]
		switch {
		case !ok:
			out = append(out, r.Slug+": in the register, not declared")
		case t != r:
			out = append(out, fmt.Sprintf("%s: declared %+v, register has %+v", r.Slug, t, r))
		}
		delete(declared, r.Slug)
	}
	for _, t := range types {
		if _, ok := declared[t.Slug]; ok {
			out = append(out, t.Slug+": declared, not in the register")
		}
	}
	return out
}

// TestUnitProblemRegistry holds Types to the problem register, the one
// complete list of slugs, in both directions, so the server and every
// client that branches on Types agree with it.
//
// ref: decision 0022
func TestUnitProblemRegistry(t *testing.T) {
	b, err := repofiles.Read(t, filepath.Join("docs/data", "problems.json"))
	if err != nil {
		t.Fatal(err)
	}
	var reg struct {
		Records []struct {
			ID     string `json:"id"`
			Status int    `json:"status"`
			Title  string `json:"title"`
		} `json:"records"`
	}
	if err := json.Unmarshal(b, &reg); err != nil {
		t.Fatal(err)
	}
	records := make([]Type, 0, len(reg.Records))
	for _, r := range reg.Records {
		records = append(records, Type{r.ID, r.Status, r.Title})
	}
	types := Types()
	for _, d := range registryDiff(types, records) {
		t.Error(d)
	}
	if !slices.IsSortedFunc(types, func(a, b Type) int { return strings.Compare(a.Slug, b.Slug) }) {
		t.Error("Types is not ordered by slug")
	}

	got := registryDiff(
		[]Type{
			NotFound,
			{"teapot", http.StatusTeapot, "teapot"},
			{"forbidden", http.StatusForbidden, "nope"},
		},
		[]Type{NotFound, Forbidden, Unauthenticated},
	)
	want := []string{
		`forbidden: declared {Slug:forbidden Status:403 Title:nope}, register has {Slug:forbidden Status:403 Title:unauthorized: permission denied}`,
		"unauthenticated: in the register, not declared",
		"teapot: declared, not in the register",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}

// TestUnitWriteInstance checks that a problem names the request it answers
// from the X-Request-Id on the response, and keeps an instance it was
// given.
func TestUnitWriteInstance(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.Header().Set(RequestIDHeader, "req-7")
	Write(rec, NotFound.New("gone"))
	if p := decode(t, rec); p.Instance != "urn:infraweave:request:req-7" {
		t.Errorf("instance %q", p.Instance)
	}
	rec = httptest.NewRecorder()
	rec.Header().Set(RequestIDHeader, "req-7")
	given := NotFound.New("gone")
	given.Instance = "urn:infraweave:request:earlier"
	Write(rec, given)
	if p := decode(t, rec); p.Instance != given.Instance {
		t.Errorf("instance %q, want the given one", p.Instance)
	}
	rec = httptest.NewRecorder()
	Write(rec, NotFound.New("gone"))
	if p := decode(t, rec); p.Instance != "" {
		t.Errorf("instance %q outside a request", p.Instance)
	}
}

// TestUnitResponseErrorUnavailable checks that an unreachable dependency
// answers 503 with Retry-After and a detail that does not name it.
func TestUnitResponseErrorUnavailable(t *testing.T) {
	rec := httptest.NewRecorder()
	ResponseError(
		rec,
		httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil),
		fmt.Errorf("list stacks: %w: dial tcp 10.0.0.7:5432", kernel.ErrUnavailable),
	)
	p := decode(t, rec)
	if rec.Code != http.StatusServiceUnavailable || p.Type != TypePrefix+"service-unavailable" ||
		rec.Header().Get("Retry-After") != "2" || strings.Contains(p.Detail, "10.0.0.7") {
		t.Errorf("got %d %v %+v", rec.Code, rec.Header(), p)
	}
}

func TestUnitAProvidersFailureIsAnsweredWithItsStatusAndMessage(t *testing.T) {
	failure := &kernel.ProviderFailure{Provider: "Azure DevOps", Status: 503, Message: "TF400898: An internal error occurred."}
	refused := &kernel.ProviderFailure{Provider: "Azure DevOps", Status: 401, Message: "TF400813: Not authorized."}
	for _, c := range []struct {
		err          error
		status       int
		retry        string
		kind, detail string
	}{
		{
			fmt.Errorf("vcs: resolve main: %w: https://private.example: %w", kernel.ErrUnavailable, failure), http.StatusServiceUnavailable, "2",
			"service-unavailable", "Azure DevOps answered 503: TF400898: An internal error occurred; retry later.",
		},
		{
			fmt.Errorf("vcs: resolve main: %w", refused), http.StatusBadGateway, "",
			"upstream-error", "Azure DevOps answered 401: TF400813: Not authorized.",
		},
	} {
		rec := httptest.NewRecorder()
		ResponseError(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil), c.err)
		p := decode(t, rec)
		if rec.Code != c.status || rec.Header().Get("Retry-After") != c.retry || p.Type != TypePrefix+c.kind || p.Detail != c.detail {
			t.Errorf("%v: %d %v %+v", c.err, rec.Code, rec.Header(), p)
		}
	}
}

// TestUnitProblemMembers checks the extension members of the feature, tier
// and limit refusals and of field errors, and that a limit of 0 still names
// its value.
//
// ref: decisions 0021 and 0022
func TestUnitProblemMembers(t *testing.T) {
	p := FeatureNotInTier.New("no")
	p.Feature, p.Tiers = "policies", []string{"Starter", "Business"}
	l := NewLimitReached("seats", "account", 0)
	v := ValidationFailed.New("no")
	v.Errors = []FieldError{{Pointer: "/predicates/0/field", Reason: "unknown-field", Message: "m"}}
	for _, c := range []struct {
		p    Problem
		want []string
		not  []string
	}{
		{p, []string{`"feature":"policies"`, `"tiers":["Starter","Business"]`}, []string{`"limit"`, `"value"`}},
		{l, []string{`"limit":"seats"`, `"scope":"account"`, `"value":0`}, []string{`"feature"`, `"tiers"`, `"errors"`}},
		{v, []string{`"errors":[{"pointer":"/predicates/0/field","reason":"unknown-field","message":"m"}]`}, nil},
	} {
		b, err := json.Marshal(c.p)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range c.want {
			if !strings.Contains(string(b), w) {
				t.Errorf("%s lacks %s", b, w)
			}
		}
		for _, n := range c.not {
			if strings.Contains(string(b), n) {
				t.Errorf("%s carries %s", b, n)
			}
		}
	}
}

func TestUnitNewLimitReached(t *testing.T) {
	for scope, detail := range map[string]string{
		"organization": "The organization has reached its seats limit of 2.",
		"account":      "This account has reached its seats limit of 2.",
	} {
		p := NewLimitReached("seats", scope, 2)
		typed := p.Status == http.StatusForbidden && p.Type == LimitReached.New("").Type
		members := p.Limit == "seats" && p.Scope == scope && p.Value != nil && *p.Value == 2
		if !typed || !members || p.Detail != detail {
			t.Errorf("%s: %+v", scope, p)
		}
	}
}

// TestUnitResponseErrorInvalidRange checks that an error item in source
// text carries its range into the body, and that any other item has none.
func TestUnitResponseErrorInvalidRange(t *testing.T) {
	rng := &kernel.Range{
		Start: kernel.Position{Line: 2, Column: 5},
		End:   kernel.Position{Line: 2, Column: 9},
	}
	rec := httptest.NewRecorder()
	ResponseError(rec, nil, &kernel.Invalid{Detail: "refused", Errors: []kernel.FieldError{
		{
			Pointer: "/value",
			Reason:  kernel.ReasonRule,
			Message: "undefined field 'nmae'",
			Range:   rng,
		},
		{Pointer: "/name", Reason: kernel.ReasonRequired, Message: "A name is required."},
	}})
	p := decode(t, rec)
	want := []FieldError{
		{
			Pointer: "/value", Reason: kernel.ReasonRule, Message: "undefined field 'nmae'",
			Range: &Range{Start: Position{Line: 2, Column: 5}, End: Position{Line: 2, Column: 9}},
		},
		{Pointer: "/name", Reason: kernel.ReasonRequired, Message: "A name is required."},
	}
	if rec.Code != http.StatusUnprocessableEntity || !reflect.DeepEqual(p.Errors, want) {
		t.Errorf("%d %+v, want %+v", rec.Code, p.Errors, want)
	}
}

// TestUnitResponseErrorCanceled checks that a request its client gave up is
// no server failure, and that a cancellation inside the server is one.
func TestUnitResponseErrorCanceled(t *testing.T) {
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	for name, c := range map[string]struct {
		ctx  context.Context
		want int
	}{"the client left": {gone, StatusClientClosedRequest}, "the client waits": {t.Context(), http.StatusInternalServerError}} {
		rec := httptest.NewRecorder()
		ResponseError(rec, httptest.NewRequestWithContext(c.ctx, http.MethodPost, "/", nil), fmt.Errorf("poll: %w", context.Canceled))
		if rec.Code != c.want {
			t.Errorf("%s: status %d, want %d", name, rec.Code, c.want)
		}
	}
}
