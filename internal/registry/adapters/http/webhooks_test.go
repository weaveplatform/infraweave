package registryhttp_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// moduleHooks gives every module one webhook.
type moduleHooks struct {
	hook    stacksapi.Webhook
	err     error
	noChats error
}

func (h *moduleHooks) ChatChannels(_ context.Context, _ kernel.AccountID, owners []kernel.ULID) (map[kernel.ULID]stacksapi.ChatChannels, error) {
	return map[kernel.ULID]stacksapi.ChatChannels{owners[0]: {Slack: []string{"ops"}, Teams: []string{"Deploys"}}}, h.noChats
}

func (h *moduleHooks) Webhooks(_ context.Context, _ kernel.AccountID, owners []kernel.ULID) (map[kernel.ULID][]stacksapi.Webhook, error) {
	return map[kernel.ULID][]stacksapi.Webhook{owners[0]: {h.hook}}, h.err
}

func (*moduleHooks) DeletingModule(context.Context, kernel.AccountID, kernel.ULID) error { return nil }

func TestUnitAModuleShowsItsWebhooksAndChannels(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	svc := f.withIntegrations(&integrations{store: f.store})
	ctx := signedIn(t)
	if v := f.create(ctx, t); v.Integrations.Webhooks == nil || len(v.Integrations.Webhooks) != 0 {
		t.Errorf("before a reader is bound it shows %+v", v.Integrations.Webhooks)
	}
	h := &moduleHooks{hook: stacksapi.Webhook{ID: kernel.NewULID(), Endpoint: "https://hooks.example.com", Enabled: true, Retry: true}}
	svc.BindEventIntegrations(h, h)
	res, err := f.srv.Module(ctx, api.ModuleRequestObject{ModuleId: "terraform-aws-vpc"})
	if err != nil {
		t.Fatal(err)
	}
	want := []api.WebhooksIntegration{{Id: h.hook.ID.String(), Endpoint: h.hook.Endpoint, Enabled: true, RetryOnFailure: true}}
	if got := res.(api.Module200JSONResponse).Body.Integrations.Webhooks; !reflect.DeepEqual(got, want) {
		t.Errorf("it shows %+v, want %+v", got, want)
	}
	if got := res.(api.Module200JSONResponse).Body.Integrations.Slack; !got.Activated || !slices.Equal(got.ChannelNames, []string{"ops"}) {
		t.Errorf("the subscribed channels are %+v", got)
	}
	if got := res.(api.Module200JSONResponse).Body.Integrations.Teams; !got.Activated || !slices.Equal(got.ChannelNames, []string{"Deploys"}) {
		t.Errorf("the subscribed channels of Teams are %+v", got)
	}
	h.noChats = errDown
	if _, err := f.srv.Module(ctx, api.ModuleRequestObject{ModuleId: "terraform-aws-vpc"}); !errors.Is(err, errDown) {
		t.Errorf("without its channels: %v", err)
	}
	h.err = errDown
	if _, err := f.srv.Module(ctx, api.ModuleRequestObject{ModuleId: "terraform-aws-vpc"}); !errors.Is(err, errDown) {
		t.Errorf("without its webhooks: %v", err)
	}
}
