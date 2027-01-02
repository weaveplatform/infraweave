package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"reflect"
	"testing"

	configurationhttp "github.com/weaveplatform/infraweave/internal/configuration/adapters/http"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
)

// handlers are each of the partial's operations on context shared, its
// element A, stack web and attachment att, by operation ID.
func handlers(ctx context.Context, s configurationhttp.Server, att string) map[string]func() error {
	in := api.ContextInput{Name: "Shared", Space: new("team")}
	element := api.ConfigInput{Id: "B", Type: api.ENVIRONMENTVARIABLE, Value: "2"}
	return map[string]func() error{
		"contexts": func() error { _, err := s.Contexts(ctx, api.ContextsRequestObject{}); return err },
		"attachableContextsInSpace": func() error {
			_, err := s.AttachableContextsInSpace(ctx, api.AttachableContextsInSpaceRequestObject{
				Params: api.AttachableContextsInSpaceParams{Id: "app"},
			})
			return err
		},
		"searchContexts": func() error {
			_, err := s.SearchContexts(
				ctx,
				api.SearchContextsRequestObject{Body: &api.SearchInput{}},
			)
			return err
		},
		"searchContextsSuggestions": func() error {
			_, err := s.SearchContextsSuggestions(ctx, api.SearchContextsSuggestionsRequestObject{
				Body: &api.SearchSuggestionsInput{Fields: &[]string{"label"}},
			})
			return err
		},
		"searchSpaceContexts": func() error {
			_, err := s.SearchSpaceContexts(ctx, api.SearchSpaceContextsRequestObject{
				Body: &api.SearchSpaceContextsRequest{Space: "app"},
			})
			return err
		},
		"searchSpaceContextsSuggestions": func() error {
			_, err := s.SearchSpaceContextsSuggestions(
				ctx,
				api.SearchSpaceContextsSuggestionsRequestObject{
					Body: &api.SearchSpaceContextsSuggestionsRequest{
						Space: "app", Input: api.SearchSuggestionsInput{Fields: &[]string{"label"}},
					},
				},
			)
			return err
		},
		"context": func() error {
			_, err := s.Context(ctx, api.ContextRequestObject{ContextId: "shared"})
			return err
		},
		"contextCreateV2": func() error {
			other := api.ContextInput{Name: "Other", Space: new("team")}
			_, err := s.ContextCreateV2(ctx, api.ContextCreateV2RequestObject{Body: &other})
			return err
		},
		"contextUpdateV2": func() error {
			_, err := s.ContextUpdateV2(ctx, api.ContextUpdateV2RequestObject{
				ContextId: "shared", Body: &api.ContextUpdateV2Request{Input: in},
			})
			return err
		},
		"contextPatch": func() error {
			_, err := s.ContextPatch(ctx, api.ContextPatchRequestObject{
				ContextId: "shared",
				Body:      &api.MergePatch{"input": map[string]any{"description": "x"}},
			})
			return err
		},
		"contextDelete": func() error {
			_, err := s.ContextDelete(ctx, api.ContextDeleteRequestObject{
				ContextId: "shared", Params: api.ContextDeleteParams{Force: new(true)},
			})
			return err
		},
		"contextAttachedStack": func() error {
			_, err := s.ContextAttachedStack(ctx, api.ContextAttachedStackRequestObject{
				ContextId: "shared", Params: api.ContextAttachedStackParams{Id: att},
			})
			return err
		},
		"contextConfigElement": func() error {
			_, err := s.ContextConfigElement(ctx, api.ContextConfigElementRequestObject{
				ContextId: "shared", Params: api.ContextConfigElementParams{Id: "A"},
			})
			return err
		},
		"contextConfigAdd": func() error {
			_, err := s.ContextConfigAdd(ctx, api.ContextConfigAddRequestObject{
				ContextId: "shared", Body: &element,
			})
			return err
		},
		"contextConfigSet": func() error {
			_, err := s.ContextConfigSet(ctx, api.ContextConfigSetRequestObject{
				ContextId: "shared", ConfigId: "B",
				Body: &api.ConfigElementInput{Type: api.ENVIRONMENTVARIABLE, Value: new("2")},
			})
			return err
		},
		"contextConfigDelete": func() error {
			_, err := s.ContextConfigDelete(ctx, api.ContextConfigDeleteRequestObject{
				ContextId: "shared", ConfigId: "A",
			})
			return err
		},
		"contextAttach": func() error {
			_, err := s.ContextAttach(ctx, api.ContextAttachRequestObject{
				StackId: "web", ContextId: "shared", Body: &api.ContextAttachRequest{Priority: 1},
			})
			return err
		},
		"contextDetach": func() error {
			_, err := s.ContextDetach(ctx, api.ContextDetachRequestObject{AttachmentId: att})
			return err
		},
		"stackAttachableContexts": func() error {
			_, err := s.StackAttachableContexts(
				ctx,
				api.StackAttachableContextsRequestObject{StackId: "web"},
			)
			return err
		},
		"stackConfigElement": func() error {
			_, err := s.StackConfigElement(ctx, api.StackConfigElementRequestObject{
				StackId: "web", Params: api.StackConfigElementParams{Id: "S"},
			})
			return err
		},
		"stackConfigAdd": func() error {
			_, err := s.StackConfigAdd(
				ctx,
				api.StackConfigAddRequestObject{StackId: "web", Body: &element},
			)
			return err
		},
		"stackConfigSet": func() error {
			_, err := s.StackConfigSet(ctx, api.StackConfigSetRequestObject{
				StackId: "web", ConfigId: "B",
				Body: &api.ConfigElementInput{Type: api.ENVIRONMENTVARIABLE, Value: new("2")},
			})
			return err
		},
		"stackConfigDelete": func() error {
			_, err := s.StackConfigDelete(
				ctx,
				api.StackConfigDeleteRequestObject{StackId: "web", ConfigId: "S"},
			)
			return err
		},
	}
}

// TestAccStackConfigCollisionPointers answers each write's name pointer
// without disclosing the attached context or its stored value.
func TestAccStackConfigCollisionPointers(t *testing.T) {
	f := newFixture(t)
	f.create(t, "Hidden Source", "", variable("REGION", "eu"))
	if _, _, err := f.svc.Attach(t.Context(), f.admin, "hidden-source", "web", 0); err != nil {
		t.Fatal(err)
	}
	s := configurationhttp.New(f.svc, f.authz, f.spaces)
	ctx := kernel.WithPrincipal(t.Context(), f.writer)
	for pointer, call := range map[string]func() error{
		"/id": func() error {
			_, err := s.StackConfigAdd(ctx, api.StackConfigAddRequestObject{
				StackId: "web", Body: &api.ConfigInput{Id: "REGION", Type: api.ENVIRONMENTVARIABLE, Value: "us"},
			})
			return err
		},
		"/configId": func() error {
			_, err := s.StackConfigSet(ctx, api.StackConfigSetRequestObject{
				StackId: "web", ConfigId: "REGION",
				Body: &api.ConfigElementInput{Type: api.ENVIRONMENTVARIABLE, Value: new("us")},
			})
			return err
		},
	} {
		rec := httptest.NewRecorder()
		problem.ResponseError(rec, httptest.NewRequestWithContext(ctx, "POST", "/", nil), call())
		var p problem.Problem
		if err := json.NewDecoder(rec.Body).Decode(&p); err != nil {
			t.Fatal(err)
		}
		if rec.Code != 422 || p.Type != problem.TypePrefix+"validation-failed" ||
			p.Detail != "The config element is refused." || !reflect.DeepEqual(p.Errors, []problem.FieldError{{
			Pointer: pointer, Reason: "duplicate", Message: "an attached context already sets this name",
		}}) {
			t.Errorf("%s collision = %d %+v", pointer, rec.Code, p)
		}
	}
}

// TestAccHandlers checks that every operation refuses a request with no
// principal, that one the service denies answers 403 with the action,
// and that every operation fails, and not as a missing entity, when the
// spaces or the database are down.
func TestAccHandlers(t *testing.T) {
	f := newFixture(t)
	s := configurationhttp.New(f.svc, f.authz, f.spaces)
	f.create(t, "Shared", "team", variable("A", "1"))
	a, _, err := f.svc.Attach(t.Context(), f.admin, "shared", "web", 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.svc.SetStackElement(
		t.Context(),
		f.admin,
		"web",
		variable("S", "1"),
		"",
		"/id",
	); err != nil {
		t.Fatal(err)
	}
	for name, call := range handlers(context.Background(), s, a.ID.String()) {
		if err := call(); !isProblem(err, 401) {
			t.Errorf("%s with no principal = %v", name, err)
		}
	}

	_, err = s.ContextUpdateV2(
		kernel.WithPrincipal(t.Context(), f.writer),
		api.ContextUpdateV2RequestObject{
			ContextId: "shared", Body: &api.ContextUpdateV2Request{
				Input: api.ContextInput{Name: "Shared", Space: new("app")},
			},
		},
	)
	if pe, ok := errors.AsType[*problem.Error](err); !ok || pe.Problem.Status != 403 ||
		pe.Problem.Action != "CONTEXT_CREATE" {
		t.Errorf("a move the writer may not make = %v", err)
	}

	ctx := kernel.WithPrincipal(t.Context(), f.admin)
	calls := handlers(ctx, s, a.ID.String())
	f.spaces.err = errors.New("down")
	for _, name := range []string{
		"contexts", "attachableContextsInSpace", "searchContexts", "searchContextsSuggestions",
		"searchSpaceContexts", "searchSpaceContextsSuggestions", "context", "contextCreateV2",
		"contextUpdateV2", "contextPatch", "contextDelete", "contextAttachedStack", "contextAttach",
		"stackAttachableContexts",
	} {
		if err := calls[name](); err == nil || isProblem(err, 404) {
			t.Errorf("%s with the spaces down = %v", name, err)
		}
	}
	f.spaces.err = nil
	if err := calls["contextDetach"](); err != nil {
		t.Fatal(err)
	}
	f.spaces.err = errors.New("down")
	if _, _, err := f.svc.Attach(t.Context(), f.admin, "shared", "web", 0); err == nil {
		t.Error("an attach with the spaces down succeeded")
	}
	f.spaces.err = nil

	f.db.Close()
	for name, call := range calls {
		if err := call(); err == nil || isProblem(err, 404) {
			t.Errorf("%s on a closed database = %v", name, err)
		}
	}
}

// isProblem reports whether err is a problem answered with status.
func isProblem(err error, status int) bool {
	pe, ok := errors.AsType[*problem.Error](err)
	return ok && pe.Problem.Status == status
}
