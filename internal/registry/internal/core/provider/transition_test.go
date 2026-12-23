package provider_test

import (
	"errors"
	"testing"

	"github.com/weaveplatform/infraweave/internal/registry/internal/core/provider"
)

// TestUnitProviderVersionTransitions walks every status of a provider
// version with every event and checks each answer against the table a
// version's lifecycle follows. A new version is a draft; a draft is
// published or deleted, freeing its number; a published version is
// revoked; everything else is refused.
//
// ref: Spacelift's request docs, "Publish an existing Terraform provider version.",
// "Delete a draft Terraform provider version.", "Revoke a published Terraform provider version."
// ref: report 15 § 10.2; decision 0014 § "Provider versions"; C136
func TestUnitProviderVersionTransitions(t *testing.T) {
	// The schema: DRAFT is "The version currently being built."
	if provider.Draft != "DRAFT" {
		t.Errorf("a new version's status is %q, want DRAFT", provider.Draft)
	}
	type answer struct {
		to      provider.Status
		deleted bool
		refused bool
	}
	table := map[provider.Status]map[provider.Event]answer{
		"DRAFT": {
			provider.Publish: {to: "PUBLISHED"},
			provider.Delete:  {deleted: true},
			provider.Revoke:  {refused: true},
		},
		"PUBLISHED": {
			provider.Revoke:  {to: "REVOKED"},
			provider.Delete:  {refused: true},
			provider.Publish: {refused: true},
		},
		"REVOKED": {
			provider.Delete:  {refused: true},
			provider.Revoke:  {refused: true},
			provider.Publish: {refused: true},
		},
	}
	for _, from := range []provider.Status{provider.Draft, provider.Published, provider.Revoked} {
		for _, e := range []provider.Event{provider.Publish, provider.Revoke, provider.Delete} {
			want := table[from][e]
			to, deleted, err := provider.Transition(from, e)
			switch {
			case want.refused:
				if !errors.Is(err, provider.ErrInvalidState) {
					t.Errorf("Transition(%s, %v) = %s, %t, %v; want ErrInvalidState", from, e, to, deleted, err)
				}
			case err != nil || to != want.to || deleted != want.deleted:
				t.Errorf("Transition(%s, %v) = %s, %t, %v; want %s, deleted %t", from, e, to, deleted, err,
					want.to, want.deleted)
			}
		}
	}
}
