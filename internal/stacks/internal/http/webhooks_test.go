package http

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/internal/core"
)

type webhookReader struct {
	hooks map[kernel.ULID][]stacksapi.Webhook
	err   error
}

func (r webhookReader) Webhooks(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]stacksapi.Webhook, error) {
	return r.hooks, r.err
}

func TestUnitAStackShowsItsWebhooks(t *testing.T) {
	t.Parallel()
	server := New(core.New(core.Deps{Store: requestViewStore{}}), nil, requestViewAuth{}, requestViewSpaces{}, nil)
	server.BindNotificationCounts(func(context.Context, kernel.Principal, []kernel.ULID) (map[kernel.ULID]int32, error) {
		return map[kernel.ULID]int32{}, nil
	})
	p := kernel.Principal{AccountID: kernel.NewAccountID()}
	stacks := make([]core.Stack, 2)
	for i := range stacks {
		stacks[i] = core.Stack{Settings: stacksapi.Settings{Stack: stacksapi.Stack{ID: kernel.NewULID(), Slug: "web", Space: p.AccountID.ULID}, VendorConfig: []byte(`{}`)}}
	}
	hook := stacksapi.Webhook{ID: kernel.NewULID(), Endpoint: "https://hooks.example.com", Enabled: true, Retry: true}
	server.BindWebhooks(webhookReader{hooks: map[kernel.ULID][]stacksapi.Webhook{stacks[0].ID: {hook}}})
	views, err := server.views(t.Context(), p, stacks...)
	if err != nil {
		t.Fatal(err)
	}
	want := []api.WebhooksIntegration{{Id: hook.ID.String(), Endpoint: hook.Endpoint, Enabled: true, RetryOnFailure: true}}
	if got := views[0].Integrations.Webhooks; !reflect.DeepEqual(got, want) {
		t.Errorf("it shows %+v, want %+v", got, want)
	}
	if got := views[1].Integrations.Webhooks; got == nil || len(got) != 0 {
		t.Errorf("a stack without webhooks shows %+v, want an empty list", got)
	}
	broken := errors.New("the webhooks are away")
	server.BindWebhooks(webhookReader{err: broken})
	if _, err := server.views(t.Context(), p, stacks...); !errors.Is(err, broken) {
		t.Errorf("without its webhooks: %v", err)
	}
}
