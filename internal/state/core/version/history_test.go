package version

import (
	"errors"
	"reflect"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	stateapi "github.com/weaveplatform/infraweave/internal/state/api"
	"github.com/weaveplatform/infraweave/internal/state/core/model"
	"github.com/weaveplatform/infraweave/internal/state/statetest"
)

// TestUnitSearchVersions checks that a version search reads the default
// workspace of the caller's account's stack, in the stack's space, with
// the caller's input, and that a stack the account lacks or a store that
// fails answers its error.
//
// ref: decision 0010 § "Rollback, searches and retention"
func TestUnitSearchVersions(t *testing.T) {
	m := statetest.NewStore()
	vs := New(Deps{DB: statetest.DB{}, Store: m, Stacks: m})
	st := stacksapi.Stack{
		ID: kernel.NewULID(), Account: kernel.NewAccountID(), Slug: "web", Space: kernel.NewULID(),
	}
	m.Stacks = []stacksapi.Stack{st}
	p := kernel.Principal{Kind: kernel.PrincipalUser, AccountID: st.Account}
	for range 3 {
		v := model.Version{Version: stateapi.Version{ID: kernel.NewULID(), Stack: st.ID}}
		if err := m.AddVersion(t.Context(), st.Account, v); err != nil {
			t.Fatal(err)
		}
	}
	first := int32(1)
	in := search.Input{First: &first, Predicates: []search.Predicate{{
		Field: "rollback", Constraint: search.Constraint{BooleanEquals: []bool{true}},
	}}}
	res, err := vs.SearchVersions(t.Context(), p, "web", in)
	want := model.VersionScope{Target: model.Target{Account: st.Account, Stack: st.ID}, Space: st.Space}
	if err != nil || len(res.Edges) != 3 || !reflect.DeepEqual(m.Searched.In, in) ||
		m.Searched.Versions != want {
		t.Errorf("SearchVersions = %+v, %v, reading %+v", res, err, m.Searched.Versions)
	}
	if _, err := vs.SearchVersions(t.Context(), p, "api", in); !errors.Is(err,
		stacksapi.ErrNotFound) {
		t.Errorf("a search of a stack the account lacks = %v", err)
	}
	m.FailMethod = "SearchVersions"
	if _, err := vs.SearchVersions(t.Context(), p, "web", in); !errors.Is(err, statetest.ErrDown) {
		t.Errorf("a search whose store fails = %v", err)
	}
	for _, field := range []string{"createdAt", "run", "rollback", "imported"} {
		if _, ok := search.Lookup(model.VersionFields, field); !ok {
			t.Errorf("VersionFields lack %s", field)
		}
	}
	if f, _ := search.Lookup(model.VersionFields, "createdAt"); !f.Orderable || f.Type != search.Time {
		t.Errorf("createdAt = %+v, want an orderable time", f)
	}
}

// TestUnitRolledBack checks that the stacks the store finds rolled back
// answer true, and any other is absent.
//
// ref: decision 0010 § "Rollback, searches and retention"
func TestUnitRolledBack(t *testing.T) {
	m := statetest.NewStore()
	s := New(Deps{Store: m})
	acct, back, plain := kernel.NewAccountID(), kernel.NewULID(), kernel.NewULID()
	m.RolledBackStacks = []kernel.ULID{back, kernel.NewULID()}
	got, err := s.RolledBack(t.Context(), acct, []kernel.ULID{back, plain})
	if err != nil || !reflect.DeepEqual(got, map[kernel.ULID]bool{back: true}) ||
		m.Searched.Account != acct {
		t.Errorf("RolledBack = %v, %v", got, err)
	}
	m.FailMethod = "RolledBack"
	if _, err := s.RolledBack(t.Context(), acct, nil); !errors.Is(err, statetest.ErrDown) {
		t.Errorf("RolledBack with the store down = %v", err)
	}
}
