package problem

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ContentType is the media type of every problem body.
const ContentType = "application/problem+json"

// TypePrefix starts every problem type URI; the slugs are the records of
// docs/data/problems.json, which TestUnitProblemRegistry holds Types to.
const TypePrefix = "urn:infraweave:problem:"

// InstancePrefix starts every problem's instance, which names the request it
// answers.
//
// ref: decision 0022 "Correlation"
const InstancePrefix = "urn:infraweave:request:"

// RequestIDHeader carries the request ID both ways. httpkit/middleware
// sets it on the response before any handler runs, so Write finds it there
// whichever handler or guard answers.
//
// ref: decision 0017
const RequestIDHeader = "X-Request-Id"

// Type is a problem type of the register, docs/data/problems.json: its slug,
// the status it answers with and its title.
type Type struct {
	Slug   string
	Status int
	Title  string
}

// The problem types of the register, one per slug. Types lists them all,
// and TestUnitProblemRegistry holds them to the register in both directions.
var (
	InvalidRequest  = Type{"invalid-request", http.StatusBadRequest, "invalid request"}
	InvalidCursor   = Type{"invalid-cursor", http.StatusBadRequest, "Invalid cursor"}
	Unauthenticated = Type{
		"unauthenticated",
		http.StatusUnauthorized,
		"unauthorized: authentication required",
	}
	Forbidden = Type{
		"forbidden",
		http.StatusForbidden,
		"unauthorized: permission denied",
	}
	FeatureDisabled  = Type{"feature-disabled", http.StatusForbidden, "feature disabled"}
	FeatureNotInTier = Type{
		"feature-not-in-tier",
		http.StatusForbidden,
		"feature not in tier",
	}
	PreviewNotEnabled = Type{
		"preview-not-enabled",
		http.StatusForbidden,
		"preview not enabled",
	}
	LimitReached            = Type{"limit-reached", http.StatusForbidden, "limit reached"}
	InstallationUnsupported = Type{
		"installation-unsupported",
		http.StatusForbidden,
		"installation unsupported",
	}
	NotFound         = Type{"not-found", http.StatusNotFound, "not found"}
	MethodNotAllowed = Type{
		"method-not-allowed",
		http.StatusMethodNotAllowed,
		"method not allowed",
	}
	AlreadyExists       = Type{"already-exists", http.StatusConflict, "already exists"}
	InvalidState        = Type{"invalid-state", http.StatusConflict, "invalid state"}
	ResourceLocked      = Type{"resource-locked", http.StatusConflict, "resource locked"}
	IntentProjectLocked = Type{
		"intent-project-locked",
		http.StatusConflict,
		"intent project locked",
	}
	IdempotencyKeyInFlight = Type{
		"idempotency-key-in-flight",
		http.StatusConflict,
		"Idempotency key in use",
	}
	PreconditionFailed = Type{
		"precondition-failed",
		http.StatusPreconditionFailed,
		"precondition failed",
	}
	PreconditionRequired = Type{
		"precondition-required",
		http.StatusPreconditionRequired,
		"precondition required",
	}
	PayloadTooLarge = Type{
		"payload-too-large",
		http.StatusRequestEntityTooLarge,
		"payload too large",
	}
	UnsupportedMediaType = Type{
		"unsupported-media-type",
		http.StatusUnsupportedMediaType,
		"unsupported media type",
	}
	ValidationFailed = Type{
		"validation-failed",
		http.StatusUnprocessableEntity,
		"validation failed",
	}
	WebhookVerificationFailed = Type{
		"webhook-verification-failed",
		http.StatusUnprocessableEntity,
		"webhook verification failed",
	}
	IdempotencyKeyReuse = Type{
		"idempotency-key-reuse",
		http.StatusUnprocessableEntity,
		"Idempotency key reused",
	}
	RateLimited    = Type{"rate-limited", http.StatusTooManyRequests, "Rate limit exceeded"}
	InternalError  = Type{"internal-error", http.StatusInternalServerError, "internal error"}
	NotImplemented = Type{"not-implemented", http.StatusNotImplemented, "not implemented"}
	UpstreamError  = Type{"upstream-error", http.StatusBadGateway, "upstream error"}
	APIDisabled    = Type{
		"api-disabled",
		http.StatusServiceUnavailable,
		"API disabled for this caller",
	}
	ServiceUnavailable = Type{
		"service-unavailable",
		http.StatusServiceUnavailable,
		"service unavailable",
	}
)

// Types is every problem type, ordered by slug: the list a client such as
// pkg/sdk branches on.
func Types() []Type {
	types := []Type{
		InvalidRequest, InvalidCursor, Unauthenticated, Forbidden, FeatureDisabled,
		FeatureNotInTier, PreviewNotEnabled, LimitReached, InstallationUnsupported, NotFound,
		MethodNotAllowed, AlreadyExists, InvalidState, ResourceLocked,
		IntentProjectLocked, IdempotencyKeyInFlight, PreconditionFailed, PreconditionRequired,
		PayloadTooLarge, UnsupportedMediaType, ValidationFailed,
		WebhookVerificationFailed, IdempotencyKeyReuse, RateLimited, InternalError,
		NotImplemented, UpstreamError, APIDisabled, ServiceUnavailable,
	}
	slices.SortFunc(types, func(a, b Type) int { return strings.Compare(a.Slug, b.Slug) })
	return types
}

// New is a problem of type t.
func (t Type) New(detail string) Problem {
	return Problem{Type: TypePrefix + t.Slug, Title: t.Title, Status: t.Status, Detail: detail}
}

// NewLimitReached is the 403 limit-reached for a creation refused at
// limit's value in scope, organization or account, with the three as
// members, so a client reads which limit to raise and who can.
//
// ref: decision 0022
func NewLimitReached(limit, scope string, value int64) Problem {
	whose := "The organization has"
	if scope == "account" {
		whose = "This account has"
	}
	p := LimitReached.New(fmt.Sprintf("%s reached its %s limit of %d.", whose, limit, value))
	p.Limit, p.Scope, p.Value = limit, scope, &value
	return p
}

// Error is an error of type t, for a handler to return so ResponseError
// answers with it.
func (t Type) Error(detail string) *Error { return &Error{Problem: t.New(detail)} }

// Error is a handler error that carries the problem to answer with.
type Error struct {
	Problem Problem
}

func (e *Error) Error() string { return e.Problem.Title + ": " + e.Problem.Detail }

// Problem is one problem detail. Field names match the Problem schema.
type Problem struct {
	Type     string `json:"type,omitempty"`
	Title    string `json:"title"`
	Status   int    `json:"status"`
	Detail   string `json:"detail,omitempty"`
	Instance string `json:"instance,omitempty"`

	// Feature is the feature of feature-disabled, feature-not-in-tier and
	// preview-not-enabled, and Tiers, for feature-not-in-tier, the tiers
	// that hold it, smallest first.
	Feature string   `json:"feature,omitempty"`
	Tiers   []string `json:"tiers,omitempty"`
	// Limit, Scope and Value are limit-reached's: the limit, organization
	// or account, and that scope's value, which may be 0.
	Limit string `json:"limit,omitempty"`
	Scope string `json:"scope,omitempty"`
	Value *int64 `json:"value,omitempty"`
	// Action is forbidden's, when an action decided it: the action the
	// caller may not perform.
	Action string `json:"action,omitempty"`
	// LockedBy is resource-locked's: who holds the lock.
	LockedBy string `json:"lockedBy,omitempty"`
	// Errors are invalid-request's and validation-failed's: each field
	// the server refused.
	Errors []FieldError `json:"errors,omitempty"`
}

// FieldError is a field of a request the server refused: a JSON Pointer
// into the body, or #/query/<name>, #/path/<name> or #/header/<name>; a
// reason clients branch on; and a message for people.
//
// ref: decision 0022
type FieldError struct {
	Pointer string `json:"pointer"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
	// Range is where in an expression or template the fault lies.
	Range *Range `json:"range,omitempty"`
}

// Range is a span of source text, from Start up to but not including End.
type Range struct {
	Start Position `json:"start"`
	End   Position `json:"end"`
}

// Position is a place in source text, its line and column counted from 1.
type Position struct {
	Line   int `json:"line"`
	Column int `json:"column"`
}

// Write sends p with its status. The status line and the body's status are
// the same number, as RFC 9457 requires. A p without an instance gets the
// request's, from the X-Request-Id the response already carries, so an
// operator finds the request's log lines from the body alone.
func Write(w http.ResponseWriter, p Problem) {
	if id := w.Header().Get(RequestIDHeader); p.Instance == "" && id != "" {
		p.Instance = InstancePrefix + id
	}
	w.Header().Set("Content-Type", ContentType)
	w.WriteHeader(p.Status)
	// The header is already sent; a failed write means the client has gone.
	_ = json.NewEncoder(w).Encode(p)
}

// NotImplementedError is returned by the generated UnimplementedStrict for
// every operation a family hasn't implemented yet.
type NotImplementedError struct {
	// OperationID is the operation's operationId in the API.
	OperationID string
	// Route is the method and path template, such as "GET /stacks".
	Route string
}

func (e *NotImplementedError) Error() string {
	return fmt.Sprintf("%s (%s) is not implemented yet", e.OperationID, e.Route)
}

// Internal answers 500 with a generic detail, for a failure whose cause must
// not reach the client.
func Internal(w http.ResponseWriter) {
	Write(w, InternalError.New("The server failed to handle the request."))
}

// UnavailableRetryAfter is the Retry-After of service-unavailable. pkg/sdk's
// DefaultRetry tries five times, so two seconds rides out a database
// failover or restart of about eight seconds without retrying any faster.
const UnavailableRetryAfter = 2 * time.Second

// Unavailable answers 503 service-unavailable with Retry-After, for a
// request that failed because a dependency cannot be reached now.
func Unavailable(w http.ResponseWriter) {
	unavailable(w, "infraweave cannot reach a dependency it needs; retry later.")
}

func unavailable(w http.ResponseWriter, detail string) {
	w.Header().Set("Retry-After", strconv.Itoa(int(UnavailableRetryAfter/time.Second)))
	Write(w, ServiceUnavailable.New(detail))
}

// Failure answers an unexpected error: Unavailable when it is
// kernel.ErrUnavailable, so the client retries, and Internal otherwise.
// Neither detail names the cause, but for a *kernel.ProviderFailure, whose
// provider's status and message the detail gives: it is upstream-error
// unless err is kernel.ErrUnavailable too.
func Failure(w http.ResponseWriter, err error) {
	if f, ok := errors.AsType[*kernel.ProviderFailure](err); ok {
		if errors.Is(err, kernel.ErrUnavailable) {
			unavailable(w, f.Detail()+"; retry later.")
			return
		}
		Write(w, UpstreamError.New(f.Detail()+"."))
		return
	}
	if errors.Is(err, kernel.ErrUnavailable) {
		Unavailable(w)
		return
	}
	Internal(w)
}

// RequestError answers a request the generated handler couldn't decode
// (a malformed body or parameter) with 400, or with TooLarge's 413 when
// its body ran past the server's bound.
func RequestError(w http.ResponseWriter, _ *http.Request, err error) {
	if tooLarge, ok := errors.AsType[*http.MaxBytesError](err); ok {
		Write(w, TooLarge(tooLarge.Limit))
		return
	}
	Write(w, InvalidRequest.New(err.Error()))
}

// BodyError answers a request whose body could not be read: TooLarge's 413
// when it ran past the server's bound, an *http.MaxBytesError, and 400
// invalid-request otherwise.
func BodyError(w http.ResponseWriter, err error) {
	if tooLarge, ok := errors.AsType[*http.MaxBytesError](err); ok {
		Write(w, TooLarge(tooLarge.Limit))
		return
	}
	Write(w, InvalidRequest.New("The request body could not be read."))
}

// TooLarge is payload-too-large for a body over limit bytes.
func TooLarge(limit int64) Problem {
	return PayloadTooLarge.New(fmt.Sprintf("A request body may carry at most %d bytes.", limit))
}

// StatusClientClosedRequest is the status of a request its client gave up,
// which no client reads: it keeps the request log and the error rate from
// counting a worker that ends its own long poll as a server failure.
const StatusClientClosedRequest = 499

// ResponseError answers an error a strict handler returned: its problem for
// an *Error, 501 naming the operation for a stub, 412 for kernel.ErrStale,
// and Failure's 503, 502 or 500 otherwise, whose details are generic so internal errors never reach the
// client.
func ResponseError(w http.ResponseWriter, r *http.Request, err error) {
	if !answered(w, r, err) {
		Failure(w, err)
	}
}

// LoggedResponseError is ResponseError that logs to log each error Failure
// answers, whose cause the answer hides from the client and so only the log
// can tell. The request's context gives the line its request ID.
func LoggedResponseError(log *slog.Logger) func(http.ResponseWriter, *http.Request, error) {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		if !answered(w, r, err) {
			log.ErrorContext(r.Context(), "request failed", "error", err)
			Failure(w, err)
		}
	}
}

// answered answers err when it is an outcome a client may know, and reports
// whether it was.
func answered(w http.ResponseWriter, r *http.Request, err error) bool {
	if errors.Is(err, context.Canceled) && errors.Is(r.Context().Err(), context.Canceled) {
		w.WriteHeader(StatusClientClosedRequest)
		return true
	}
	if pe, ok := errors.AsType[*Error](err); ok {
		Write(w, pe.Problem)
		return true
	}
	if nie, ok := errors.AsType[*NotImplementedError](err); ok {
		Write(w, NotImplemented.New(nie.Error()))
		return true
	}
	if inv, ok := errors.AsType[*kernel.Invalid](err); ok {
		Write(w, refused(inv))
		return true
	}
	if errors.Is(err, kernel.ErrStale) {
		Write(
			w,
			PreconditionFailed.New(
				"The If-Match names no version the entity has now; read it again.",
			),
		)
		return true
	}
	return false
}

// refused is validation-failed naming each field the rules of inv refused,
// with inv's detail.
func refused(inv *kernel.Invalid) Problem {
	p := ValidationFailed.New(inv.Detail)
	for _, e := range inv.Errors {
		fe := FieldError{Pointer: e.Pointer, Reason: e.Reason, Message: e.Message}
		if e.Range != nil {
			fe.Range = &Range{
				Start: Position(e.Range.Start),
				End:   Position(e.Range.End),
			}
		}
		p.Errors = append(p.Errors, fe)
	}
	return p
}
