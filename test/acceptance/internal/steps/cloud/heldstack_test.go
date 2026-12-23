package cloud

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// attachedAPI models the deletes of a server whose context is attached to
// a stack: it refuses the context's while the stack exists, as the
// product does, and records each delete it accepts or refuses, in order.
type attachedAPI struct {
	mu      sync.Mutex
	stacks  []string
	deletes []string
}

func (a *attachedAPI) router() http.Handler {
	r := chi.NewRouter()
	r.Delete("/api/v1/{collection}/{id}", func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		defer a.mu.Unlock()
		c, id := chi.URLParam(r, "collection"), chi.URLParam(r, "id")
		a.deletes = append(a.deletes, c+"/"+id)
		switch {
		case c == "contexts" && len(a.stacks) > 0:
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = w.Write([]byte(`{"status":422,"detail":"context still has attachments"}`))
		case c == "stacks":
			a.stacks = slices.DeleteFunc(a.stacks, func(s string) bool { return s == id })
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	return r
}

func TestUnitAHeldStackIsDeletedBeforeTheContextAttachedToIt(t *testing.T) {
	api := &attachedAPI{stacks: []string{"fed-aws-server"}}
	srv := httptest.NewServer(api.router())
	t.Cleanup(srv.Close)
	w := harness.StepWorld(t, harness.Process, &deployment.Manifest{})
	w.Servers = append(w.Servers, &harness.Server{URL: srv.URL})
	w.Tokens[relyingPartyToken] = "token"
	released := false
	r := &relyingPartySteps{w: w, held: &heldStack{
		slug: "fed-aws-server", context: "acc-0-fed-aws-server",
		integrations: []string{"/api/v1/aws-integrations/role"},
		release:      func() { released = true },
	}}
	if err := r.releaseStack(t.Context()); err != nil {
		t.Fatalf("releasing a stack whose context is attached to it: %v", err)
	}
	if want := []string{"stacks/fed-aws-server", "aws-integrations/role", "contexts/acc-0-fed-aws-server"}; !slices.Equal(api.deletes, want) {
		t.Errorf("deleted %v; want %v", api.deletes, want)
	}
	if !released || r.held != nil {
		t.Errorf("the slug is released: %t, still held: %v", released, r.held)
	}
}
