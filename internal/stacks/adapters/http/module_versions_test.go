package stackshttp

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/core/stack"
)

// versionReader answers view as the one module version every stack uses,
// or fails with err.
type versionReader struct {
	view string
	err  error
}

func (r versionReader) ModuleVersionsUsed(_ context.Context, _ kernel.Principal, stacks []kernel.ULID) (map[kernel.ULID][]stacksapi.ModuleVersion, error) {
	out := map[kernel.ULID][]stacksapi.ModuleVersion{}
	for _, id := range stacks {
		out[id] = []stacksapi.ModuleVersion{{View: json.RawMessage(r.view)}}
	}
	return out, r.err
}

// TestUnitModuleVersionsUsedView checks that a stack's view lists the
// module versions it uses, none while no domain is bound, and that a
// failed read or a version that does not decode fails the view.
func TestUnitModuleVersionsUsedView(t *testing.T) {
	t.Parallel()
	server := New(stack.New(stack.Deps{Store: requestViewStore{}}), nil, requestViewAuth{}, requestViewSpaces{}, nil)
	account := kernel.NewAccountID()
	stacks := []stack.Stack{{Settings: stacksapi.Settings{
		Stack: stacksapi.Stack{ID: kernel.NewULID(), Slug: "web", Space: account.ULID}, VendorConfig: []byte(`{}`),
	}}}
	p := kernel.Principal{AccountID: account}
	views, err := server.views(t.Context(), p, stacks...)
	if err != nil || views[0].ModuleVersionsUsed == nil || len(views[0].ModuleVersionsUsed) != 0 {
		t.Fatalf("an unbound domain lists %+v, %v, want an empty list", views, err)
	}
	server.BindModuleVersions(versionReader{view: `{"number":"1.2.3"}`})
	if views, err = server.views(t.Context(), p, stacks...); err != nil || len(views[0].ModuleVersionsUsed) != 1 ||
		views[0].ModuleVersionsUsed[0].Number != "1.2.3" {
		t.Errorf("views = %+v, %v, want the version 1.2.3", views, err)
	}
	broken := errors.New("registry unavailable")
	server.BindModuleVersions(versionReader{err: broken})
	if _, err := server.views(t.Context(), p, stacks...); !errors.Is(err, broken) {
		t.Errorf("a failed read = %v, want its error", err)
	}
	server.BindModuleVersions(versionReader{view: `[]`})
	if _, err := server.views(t.Context(), p, stacks...); err == nil {
		t.Error("a version that does not decode made a view")
	}
}
