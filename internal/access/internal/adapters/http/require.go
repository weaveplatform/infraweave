package http

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/access/internal/core/authz"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

// bodyPeek is how much of a request body a body subject reads for its
// field. A create's body is far smaller; one larger decides on the top
// space, which no caller can be allowed more on than on the space it
// names.
const bodyPeek = 1 << 20

// Subjects are the space lookups of each kind of entity, which the
// domains that own them register before the API serves.
type Subjects struct {
	mu     sync.RWMutex
	lookup map[string]accessapi.SpaceOf
}

// NewSubjects returns an empty set of lookups.
func NewSubjects() *Subjects { return &Subjects{lookup: map[string]accessapi.SpaceOf{}} }

// Register makes f the lookup of entity's spaces.
func (s *Subjects) Register(entity string, f accessapi.SpaceOf) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lookup[entity] = f
}

func (s *Subjects) of(entity string) (accessapi.SpaceOf, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	f, ok := s.lookup[entity]
	return f, ok
}

// Require is accessapi.Requirer over an authorizer and the subjects'
// lookups.
type Require struct {
	authz    accessapi.Authorizer
	subjects *Subjects
}

var _ accessapi.Requirer = Require{}

// NewRequire returns the middleware source deciding with authz, finding
// entities' spaces through subjects.
func NewRequire(authz accessapi.Authorizer, subjects *Subjects) Require {
	return Require{authz: authz, subjects: subjects}
}

// Middleware decides each request require names an operation for, by
// its subject:
//   - account decides the action on the account's top space, and any in
//     the space where the caller holds it, answering 403 when it may not;
//   - organization and list pass: the organization's own rule, in the
//     operation's service, decides an organization operation, and a
//     list's handler filters with Reachable;
//   - a path, body or query subject finds the entity's space, answering
//     404 for an entity the account lacks or one whose space the caller
//     cannot read, with one body for both, then 403 when it may not
//     perform the action there. An entity kind no domain registers answers 501, as no
//     domain serves its operations.
//
// A request with no principal passes, as only a public route has none.
func (q Require) Middleware(require func(*http.Request) (accessapi.Required, bool)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			req, ok := require(r)
			p, authenticated := kernel.PrincipalFrom(r.Context())
			if !ok || !authenticated {
				next.ServeHTTP(w, r)
				return
			}
			id := entityID(r, req)
			err := q.decide(r.Context(), p, req, id)
			switch {
			case err == nil:
				ctx := accessapi.WithRedecide(r.Context(), func(ctx context.Context, p kernel.Principal) error {
					err := q.decide(ctx, p, req, id)
					if errors.Is(err, errHidden) || errors.Is(err, errForbidden) {
						return accessapi.ErrNotAllowed
					}
					return err
				})
				next.ServeHTTP(w, r.WithContext(ctx))
			case errors.Is(err, errHidden):
				hidden(w, req.Subject.Entity, id)
			case errors.Is(err, errForbidden):
				forbid(w, req)
			default:
				problem.ResponseError(w, r, err)
			}
		})
	}
}

// The refusals of decide: an entity that is missing or that the caller cannot
// read, and an action it may not perform.
var (
	errHidden    = errors.New("the subject is missing or hidden")
	errForbidden = errors.New("the action is not allowed")
)

// decide refuses with errHidden or errForbidden what p may not do of req on
// the entity id; any other error is a check that failed.
func (q Require) decide(ctx context.Context, p kernel.Principal, req accessapi.Required, id string) error {
	var (
		allowed bool
		err     error
	)
	switch req.Subject.Kind {
	case accessapi.SubjectOrganization, accessapi.SubjectList:
		return nil
	case accessapi.SubjectAccount:
		allowed, err = anyOf(req, func(a accessapi.Action) (bool, error) {
			return q.authz.Authorize(ctx, p, a, p.AccountID.ULID)
		})
	case accessapi.SubjectAny:
		allowed, err = anyOf(req, func(a accessapi.Action) (bool, error) {
			return q.authz.Holds(ctx, p, a)
		})
	default:
		allowed, err = q.decideEntity(ctx, p, req, id)
	}
	if err == nil && !allowed {
		return errForbidden
	}
	return err
}

// entityID is the entity that r names as req's subject, empty when it names
// none, which decides on the top space.
func entityID(r *http.Request, req accessapi.Required) string {
	switch s := req.Subject; s.Kind {
	case accessapi.SubjectBody:
		return bodyField(r, s.Field)
	case accessapi.SubjectQuery:
		return r.URL.Query().Get(s.Param)
	default:
		return req.Params[s.Param]
	}
}

// decideEntity decides a path, body or query subject.
func (q Require) decideEntity(ctx context.Context, p kernel.Principal, req accessapi.Required, id string) (bool, error) {
	s := req.Subject
	lookup, ok := q.subjects.of(s.Entity)
	if !ok {
		//nolint:wrapcheck // a problem, answered as it is
		return false, problem.NotImplemented.Error(fmt.Sprintf("No domain serves the %s this operation acts on yet.", s.Entity))
	}
	space := p.AccountID.ULID
	if id != "" {
		var err error
		space, err = lookup(ctx, p.AccountID, id)
		switch {
		case errors.Is(err, accessapi.ErrNoSubject):
			return false, errHidden
		case err != nil:
			return false, err
		}
	}
	read, err := q.authz.Authorize(ctx, p, accessapi.ActionSpaceRead, space)
	switch {
	case err != nil:
		return false, err //nolint:wrapcheck // the authorizer names the check
	case !read:
		return false, errHidden
	}
	// The evaluator decides an action without its subject, so the
	// in-run restriction on reading runs, tasks and logs, which its
	// stack's space would allow, is applied here, once the subject is
	// known to be visible.
	if p.Kind == kernel.PrincipalRun && authz.RunDenied(req.Action, s.Entity) {
		return false, nil
	}
	return anyOf(req, func(a accessapi.Action) (bool, error) {
		return q.authz.Authorize(ctx, p, a, space)
	})
}

// bodyField is the string at the dotted field of r's JSON body, or empty
// when the body holds none, which decides on the top space. The body is
// left whole for the handler.
func bodyField(r *http.Request, field string) string {
	if r.Body == nil {
		return ""
	}
	head, err := io.ReadAll(io.LimitReader(r.Body, bodyPeek+1))
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(head), r.Body), r.Body}
	if err != nil || len(head) > bodyPeek {
		return ""
	}
	var v any
	if json.Unmarshal(head, &v) != nil {
		return ""
	}
	for name := range strings.SplitSeq(field, ".") {
		m, ok := v.(map[string]any)
		if !ok {
			return ""
		}
		v = m[name]
	}
	s, _ := v.(string)
	return s
}

// hidden answers 404 for an entity that is missing or that the caller
// cannot read, with the same detail for both, so the API never reveals
// what exists.
//
// ref: decision 0022
func hidden(w http.ResponseWriter, entity, id string) {
	problem.Write(w, problem.NotFound.New(fmt.Sprintf("No %s %q in this account.",
		strings.ReplaceAll(entity, "_", " "), id)))
}

// forbid answers 403 naming the action the caller may not perform, in
// req's Forbidden words when it has them.
func forbid(w http.ResponseWriter, req accessapi.Required) {
	detail := req.Forbidden
	if detail == "" {
		detail = fmt.Sprintf("You may not perform %s here.", req.Action)
	}
	p := problem.Forbidden.New(detail)
	p.Action = string(req.Action)
	problem.Write(w, p)
}

// anyOf reports whether decide answers true for any of req's actions,
// stopping at the first that does or fails.
func anyOf(req accessapi.Required, decide func(accessapi.Action) (bool, error)) (bool, error) {
	for _, a := range req.Actions() {
		if ok, err := decide(a); ok || err != nil {
			return ok, err
		}
	}
	return false, nil
}
