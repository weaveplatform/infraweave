package assembly

import (
	"bytes"
	"context"
	"crypto/fips140"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/pg"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// spaces is an account whose only space is its top space.
type spaces struct{ accessapi.Spaces }

func (spaces) Tree(_ context.Context, account kernel.AccountID) ([]accessapi.SpaceNode, error) {
	return []accessapi.SpaceNode{{ID: account.ULID, Slug: "acme"}}, nil
}

func (w *world) Identities(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]policyapi.PolicyIdentity, error) {
	return map[kernel.ULID]policyapi.PolicyIdentity{w.policy: {Space: w.account.ULID}}, nil
}

var errObjects = errors.New("the object store is down")

// objects keeps bodies in memory. fail refuses their removal.
type objects struct {
	mu   sync.Mutex
	kept map[string][]byte
	fail bool
}

func (o *objects) PutSealed(_ context.Context, _ objectstore.Name, key string, r io.Reader, _ int64) (objectstore.Object, error) {
	body, err := io.ReadAll(r)
	o.mu.Lock()
	defer o.mu.Unlock()
	o.kept[key] = body
	return objectstore.Object{}, err
}

func (*objects) Commit(context.Context, objectstore.Name, string) error { return nil }

func (o *objects) Open(_ context.Context, _ objectstore.Name, key string) (io.ReadCloser, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return io.NopCloser(bytes.NewReader(o.kept[key])), nil
}

func (o *objects) Delete(_ context.Context, _ objectstore.Name, key string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.fail {
		return errObjects
	}
	delete(o.kept, key)
	return nil
}

func (o *objects) size() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.kept)
}

// receiver serves on the machine's own address, because webhooks are never
// sent to loopback.
func receiver(t *testing.T, serve http.HandlerFunc) string {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		addr, ok := netip.AddrFromSlice(n.IP)
		if addr = addr.Unmap(); !ok || !addr.Is4() || !addr.IsGlobalUnicast() {
			continue
		}
		l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", netip.AddrPortFrom(addr, 0).String())
		if err != nil {
			t.Fatal(err)
		}
		routes := chi.NewRouter()
		routes.Post("/*", serve)
		s := httptest.NewUnstartedServer(routes)
		_ = s.Listener.Close()
		s.Listener = l
		s.Start()
		t.Cleanup(s.Close)
		return s.URL
	}
	t.Fatal("this machine has no address of its own")
	return ""
}

func TestAccAWebhookIsCalledAndItsLogKeptForTheRetention(t *testing.T) {
	var mu sync.Mutex
	var got []http.Header
	url := receiver(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, r.Header.Clone())
		_, _ = w.Write([]byte("thanks"))
	})
	w := newWorld(t)
	w.webhooks = true
	store := pg.New(w.db, w.keys)
	hook := webhooks.Webhook{
		ID: kernel.NewULID(), Account: w.account, Space: w.account.ULID, Slug: "pager", Name: "Pager", Endpoint: url, Enabled: true,
		Labels: []string{}, Headers: []string{}, CreatedAt: w.now, UpdatedAt: w.now, Version: 1,
	}
	secret := crypt.NewValue([]byte("signing-secret"))
	if err := tx.Do(t.Context(), w.db, tx.Options{}, func(ctx context.Context) error {
		return store.CreateWebhook(ctx, hook, &secret)
	}); err != nil {
		t.Fatal(err)
	}
	s := w.server(nil)
	w.raise(s, w.failure())
	w.run(s, "server-a")
	w.idle()
	if len(got) != 2 {
		t.Fatalf("the webhook got %d requests: %q", len(got), w.deliveries())
	}
	names := []string{got[0].Get("X-Infraweave-Delivery"), got[1].Get("X-Infraweave-Delivery")}
	if names[0] == names[1] || !strings.HasPrefix(got[0].Get("X-Signature-256"), "sha256=") || (got[0].Get("X-Signature") == "") != fips140.Enforced() {
		t.Errorf("the requests are %v", got)
	}
	if kept := w.objects.size(); kept != 4 {
		t.Errorf("%d bodies are kept", kept)
	}
	prune := s.domain.Cron()[0].Handler
	if err := prune(t.Context(), queue.Job{}); err != nil || w.objects.size() != 4 {
		t.Errorf("a new delivery was removed: %d left, %v", w.objects.size(), err)
	}
	w.now = w.now.Add(Defaults().Retention + time.Hour)
	if err := prune(t.Context(), queue.Job{}); err != nil || w.objects.size() != 0 || w.count(t.Context(), "SELECT count(*) FROM webhook_deliveries") != 0 {
		t.Errorf("an old delivery stayed: %d left, %v", w.objects.size(), err)
	}
	w.raise(s, w.failure())
	w.idle()
	w.objects.fail = true
	if err := s.domain.Purge(t.Context(), w.account); !errors.Is(err, errObjects) || w.count(t.Context(), "SELECT count(*) FROM webhook_deliveries") != 2 {
		t.Errorf("a purge that can't remove the bodies answers %v", err)
	}
	w.objects.fail = false
	if err := s.domain.Purge(t.Context(), w.account); err != nil || w.objects.size() != 0 || w.count(t.Context(), "SELECT count(*) FROM webhooks") != 0 {
		t.Errorf("the purge left %d bodies, %v", w.objects.size(), err)
	}
}

func TestUnitSettingsWebhooks(t *testing.T) {
	if got := DefaultWebhooks(); got.Validate() != nil || got.FIPS || got.Timeout != 10*time.Second || got.MaxBody != 5<<20 || len(got.BlockedCIDRs) != 0 {
		t.Errorf("defaults %+v, %v", got, got.Validate())
	}
	for want, change := range map[string]func(*WebhookSettings){
		"events.webhooks.timeout":       func(s *WebhookSettings) { s.Timeout = 0 },
		"at most 20s":                   func(s *WebhookSettings) { s.Timeout = 21 * time.Second },
		"events.webhooks.max_body":      func(s *WebhookSettings) { s.MaxBody = 0 },
		"events.webhooks.blocked_cidrs": func(s *WebhookSettings) { s.BlockedCIDRs = []string{"10.0.0.0"} },
	} {
		s := DefaultWebhooks()
		change(&s)
		if err := s.Validate(); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: %v, want %s", s, err, want)
		}
	}
}

func TestAccAStacksAndAModulesWebhooksAreShownAndGoWithThem(t *testing.T) {
	w := newWorld(t)
	s := w.server(nil)
	stack, module := webhooks.Owner{ID: kernel.NewULID()}, webhooks.Owner{ID: kernel.NewULID(), Module: true}
	store := pg.New(w.db, w.keys)
	in := func(run func(context.Context) error) {
		t.Helper()
		if err := tx.Do(t.Context(), w.db, tx.Options{}, run); err != nil {
			t.Fatal(err)
		}
	}
	for _, owner := range []webhooks.Owner{stack, module} {
		in(func(ctx context.Context) error {
			return store.CreateWebhook(ctx, webhooks.Webhook{
				ID: kernel.NewULID(), Account: w.account, Owner: owner, Endpoint: "https://hooks.example.com", CreatedAt: w.now, UpdatedAt: w.now, Version: 1,
			}, nil)
		})
	}
	shown := func() int {
		t.Helper()
		all, err := s.domain.EventIntegrations().Webhooks(t.Context(), w.account, []kernel.ULID{stack.ID, module.ID})
		if err != nil {
			t.Fatal(err)
		}
		return len(all)
	}
	if n := shown(); n != 2 {
		t.Errorf("%d owners show webhooks, want 2", n)
	}
	owner := s.domain.WebhookOwner()
	in(func(ctx context.Context) error {
		return owner.Deleting(ctx, stacksapi.Stack{ID: stack.ID, Account: w.account})
	})
	in(func(ctx context.Context) error { return owner.DeletingModule(ctx, w.account, module.ID) })
	if n := shown(); n != 0 {
		t.Errorf("%d owners show webhooks after their delete", n)
	}
}
