package stackshttp

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	"github.com/weaveplatform/infraweave/internal/stacks/core/stack"
)

type webhookReader struct {
	hooks   map[kernel.ULID][]stacksapi.Webhook
	err     error
	chats   map[kernel.ULID]stacksapi.ChatChannels
	noChats error
}

func (r webhookReader) ChatChannels(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]stacksapi.ChatChannels, error) {
	return r.chats, r.noChats
}

func (r webhookReader) Webhooks(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID][]stacksapi.Webhook, error) {
	return r.hooks, r.err
}

func TestUnitAStackShowsItsWebhooksAndChannels(t *testing.T) {
	t.Parallel()
	server := New(stack.New(stack.Deps{Store: requestViewStore{}}), nil, requestViewAuth{}, requestViewSpaces{}, nil)
	server.BindNotificationCounts(func(context.Context, kernel.Principal, []kernel.ULID) (map[kernel.ULID]int32, error) {
		return map[kernel.ULID]int32{}, nil
	})
	p := kernel.Principal{AccountID: kernel.NewAccountID()}
	stacks := make([]stack.Stack, 2)
	for i := range stacks {
		stacks[i] = stack.Stack{Settings: stacksapi.Settings{Stack: stacksapi.Stack{ID: kernel.NewULID(), Slug: "web", Space: p.AccountID.ULID}, VendorConfig: []byte(`{}`)}}
	}
	hook := stacksapi.Webhook{ID: kernel.NewULID(), Endpoint: "https://hooks.example.com", Enabled: true, Retry: true}
	server.BindEventIntegrations(
		webhookReader{
			hooks: map[kernel.ULID][]stacksapi.Webhook{stacks[0].ID: {hook}},
			chats: map[kernel.ULID]stacksapi.ChatChannels{stacks[0].ID: {Slack: []string{"ops"}, Teams: []string{"Deploys"}}},
		},
	)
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
	if got, none := views[0].Integrations.Slack, views[1].Integrations.Slack; !got.Activated || !slices.Equal(got.ChannelNames, []string{"ops"}) || none.Activated ||
		none.ChannelNames == nil {
		t.Errorf("the subscribed channels are %+v and %+v", got, none)
	}
	if got, none := views[0].Integrations.Teams, views[1].Integrations.Teams; !got.Activated || !slices.Equal(got.ChannelNames, []string{"Deploys"}) || none.Activated ||
		none.ChannelNames == nil {
		t.Errorf("the subscribed channels of Teams are %+v and %+v", got, none)
	}
	broken := errors.New("the webhooks are away")
	server.BindEventIntegrations(webhookReader{err: broken})
	if _, err := server.views(t.Context(), p, stacks...); !errors.Is(err, broken) {
		t.Errorf("without its webhooks: %v", err)
	}
	server.BindEventIntegrations(webhookReader{noChats: broken})
	if _, err := server.views(t.Context(), p, stacks...); !errors.Is(err, broken) {
		t.Errorf("without its channels: %v", err)
	}
}
