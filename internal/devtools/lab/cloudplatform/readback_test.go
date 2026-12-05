package cloudplatform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

func TestUnitReadbackKeepsLiveResourcesAndRecordsScheduledDeletion(t *testing.T) {
	t.Parallel()
	owner := journal.NewOwner()
	entry := &journal.Cloud{
		Cluster: json.RawMessage(`{"name":"lab-workers","owned":true}`),
		Stages:  map[string]string{"cluster": "destroyed"},
		Inventory: []json.RawMessage{
			resourceJSON(owner, "key", "projects/example/locations/global/keyRings/lab/cryptoKeys/one", true),
			resourceJSON(owner, "network", "network-1", true),
			resourceJSON(owner, "network", "borrowed-network", false),
		},
	}
	provider := &fakeReadback{
		found:   []string{"//cloudkms.googleapis.com/projects/example/locations/global/keyRings/lab/cryptoKeys/one", "runner-vm"},
		cluster: true,
		states: map[string]DeletionState{
			"projects/example/locations/global/keyRings/lab/cryptoKeys/one": Scheduled,
			"network-1": Present,
		},
	}
	result, err := readCloud(t.Context(), provider, owner, entry, true)
	if err != nil || !slices.Equal(result.Remaining, []string{"cluster lab-workers", "network-1", "runner-vm"}) || len(result.Scheduled) != 1 {
		t.Fatalf("readback = %+v, %v", result, err)
	}
	if slices.Contains(provider.checked, "borrowed-network") || result.Scheduled[0].Kind != "key" {
		t.Fatalf("checked a borrowed network or omitted scheduled key: %+v", result)
	}
}

func TestUnitReadbackMatchesOnlyTheScheduledResourceAcrossProviderIDForms(t *testing.T) {
	t.Parallel()
	const googleKey = "projects/fixture-project/locations/global/keyRings/lab/cryptoKeys/signing"
	const azureKey = "/subscriptions/fixture-subscription/resourceGroups/run/providers/Microsoft.KeyVault/vaults/fixture/keys/signing"
	for _, tc := range []struct {
		name, recorded, indexed, unrelated string
		identifiers                        map[string]string
	}{
		{
			name: "Google project number", recorded: googleKey,
			indexed:     "//cloudkms.googleapis.com/" + strings.Replace(googleKey, "fixture-project", "123456789012", 1),
			unrelated:   "//cloudkms.googleapis.com/" + strings.Replace(googleKey, "fixture-project", "other-project", 1),
			identifiers: map[string]string{"project_number": "123456789012", "project_id": "fixture-project"},
		},
		{
			name: "Azure resource casing", recorded: azureKey,
			indexed:   strings.ToUpper(azureKey),
			unrelated: strings.Replace(azureKey, "fixture-subscription", "other-subscription", 1),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			owner := journal.NewOwner()
			entry := &journal.Cloud{Identifiers: tc.identifiers, Inventory: []json.RawMessage{resourceJSON(owner, "key", tc.recorded, true)}}
			provider := &fakeReadback{found: []string{tc.indexed, tc.unrelated}, states: map[string]DeletionState{tc.recorded: Scheduled}}
			result, err := readCloud(t.Context(), provider, owner, entry, false)
			if err != nil || !slices.Equal(result.Remaining, []string{tc.unrelated}) || !slices.Equal(result.Scheduled, []ScheduledRemoval{{Kind: "key", ID: tc.recorded}}) {
				t.Fatalf("expected only the recorded key to count as scheduled, got %+v, %v", result, err)
			}
		})
	}
}

func TestUnitReadbackRejectsUnavailableOrUnrecordedClouds(t *testing.T) {
	t.Parallel()
	owner := journal.NewOwner()
	unknown := errors.New("permission denied")
	entry := &journal.Cloud{
		Cluster: json.RawMessage(`{"name":"lab-workers","owned":true}`),
		Stages:  map[string]string{"cluster": "destroyed"},
	}
	if _, err := readCloud(t.Context(), &fakeReadback{err: unknown}, owner, entry, true); !errors.Is(err, unknown) {
		t.Fatalf("failed provider query was accepted: %v", err)
	}
	entry.Stages["cluster"] = "unrecorded"
	if _, err := readCloud(t.Context(), &fakeReadback{}, owner, entry, true); !errors.Is(err, ErrReadback) {
		t.Fatalf("unrecorded changes were accepted: %v", err)
	}
	entry.Stages["cluster"] = "destroyed"
	result, err := waitForReadback(t.Context(), &fakeReadback{cluster: true}, owner, entry, time.Millisecond, true)
	if !errors.Is(err, context.DeadlineExceeded) || !slices.Equal(result.Remaining, []string{"cluster lab-workers"}) {
		t.Fatalf("expected a deadline with the cluster retained, got %+v, %v", result, err)
	}
}

func TestUnitMulticloudReadbackWaitsForEveryProviderWithoutSerializingThem(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	googleStarted := make(chan struct{})
	providers := map[string]ReadbackProvider{
		"aws": &readbackBarrier{search: func(ctx context.Context) error {
			select {
			case <-googleStarted:
				return nil
			case <-ctx.Done():
				return context.Cause(ctx)
			}
		}},
		"google": &readbackBarrier{search: func(context.Context) error {
			close(googleStarted)
			return errors.New("resource inventory denied")
		}},
	}
	j := &journal.Deployment{Owner: journal.NewOwner(), CleanupSeconds: 60, Clouds: make(map[string]*journal.Cloud)}
	for name := range providers {
		j.Clouds[name] = &journal.Cloud{Cluster: json.RawMessage(`{"name":"lab-workers","owned":false}`)}
	}
	report, err := readClouds(ctx, j, providers)
	if len(report) != len(providers) || report["aws"].Error != "" || report["google"].Error == "" ||
		!errors.Is(err, ErrReadback) || !strings.Contains(err.Error(), "google: owner search: resource inventory denied") {
		t.Fatalf("expected every provider's result with only Google failing, got %+v, %v", report, err)
	}
}

type readbackBarrier struct {
	fakeReadback
	search func(context.Context) error
}

func (p *readbackBarrier) FindOwned(ctx context.Context, _ map[string]string, _ string) ([]string, error) {
	return nil, p.search(ctx)
}

func resourceJSON(owner, kind, id string, owned bool) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"kind":%q,"id":%q,"scope":"example","owned":%t,"owner":%q,"lifecycle":"cluster"}`,
		kind, id, owned, owner))
}

type fakeReadback struct {
	found, checked []string
	cluster        bool
	states         map[string]DeletionState
	err            error
}

func (*fakeReadback) CheckIdentity(context.Context, map[string]string) error { return nil }

func (f *fakeReadback) FindOwned(context.Context, map[string]string, string) ([]string, error) {
	return f.found, f.err
}

func (f *fakeReadback) ClusterPresent(context.Context, map[string]string, string) (bool, error) {
	return f.cluster, f.err
}

func (f *fakeReadback) ResourceState(_ context.Context, _ map[string]string, _, id string) (DeletionState, error) {
	f.checked = append(f.checked, id)
	return f.states[id], f.err
}
