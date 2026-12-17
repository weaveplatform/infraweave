package providertest

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"unicode"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/ciidentity"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// Scene is a situation a subject's cloud must be staged in.
type Scene int

const (
	// IdentityMatches stages credentials that resolve to Identifiers.
	IdentityMatches Scene = iota + 1
	// IdentityDiffers stages credentials that resolve to another account.
	IdentityDiffers
	// ClusterAbsent, ClusterNotReady and ClusterReady stage the cluster
	// called ClusterName as absent, existing but not serving, and serving.
	ClusterAbsent
	ClusterNotReady
	ClusterReady
	// ClusterUnavailable stages a cluster readback the cloud refuses for a
	// reason other than the cluster's absence.
	ClusterUnavailable
	// OwnedNone stages no resource of Owner.
	OwnedNone
	// OwnedSome stages resources of Owner and of OtherOwner, each labelled
	// with its owner.
	OwnedSome
	// OwnedUnavailable stages an owner search the cloud refuses.
	OwnedUnavailable
	// PresentYes, PresentNo and PresentUnavailable stage the subject's
	// Probe as existing, gone, and a readback the cloud refuses.
	PresentYes
	PresentNo
	PresentUnavailable
	// QuotaKnown stages a regional vCPU quota with Headroom vCPUs free.
	QuotaKnown
)

var sceneNames = []string{
	"IdentityMatches", "IdentityDiffers", "ClusterAbsent", "ClusterNotReady", "ClusterReady", "ClusterUnavailable",
	"OwnedNone", "OwnedSome", "OwnedUnavailable", "PresentYes", "PresentNo", "PresentUnavailable", "QuotaKnown",
}

func (s Scene) String() string {
	if s >= IdentityMatches && int(s) <= len(sceneNames) {
		return sceneNames[s-1]
	}
	return fmt.Sprintf("Scene(%d)", int(s))
}

// The names and numbers the scenes stage.
const (
	// Owner is the owner whose resources OwnedSome stages and Owned asks
	// for; OtherOwner is another run's.
	Owner      = "iw-lab-contract-owner"
	OtherOwner = "iw-lab-contract-other"
	// ClusterName is the cluster the cluster scenes stage.
	ClusterName = "iw-lab-contract-cluster"
	// Headroom is the vCPU headroom QuotaKnown stages.
	Headroom = 12
)

// Subject is one provider under the contract.
type Subject struct {
	Provider provider.Provider
	// Identifiers are valid identifiers of the account the scenes stage;
	// Other are valid identifiers of another account, which no scene's
	// credentials resolve to. Their values are distinctive enough that no
	// error text holds one by chance.
	Identifiers, Other provider.Identifiers
	// Probe is the resource the Present scenes stage, of a kind the
	// provider's Reaper deletes.
	Probe provider.Resource
	// Arrange stages scene, replacing whatever the previous one staged.
	Arrange func(t *testing.T, scene Scene)
}

// errs keeps every error the provider returned, which must not name any
// identifier value.
type errs struct{ all []error }

func (e *errs) keep(err error) error {
	if err != nil {
		e.all = append(e.all, err)
	}
	return err
}

// Run holds s to the contract every provider passes, one subtest per
// clause, in order.
func Run(t *testing.T, s Subject) {
	t.Helper()
	e := &errs{}
	t.Run("names", func(t *testing.T) { names(t, s) })
	t.Run("identifier keys", func(t *testing.T) { identifierKeys(t, s, e) })
	t.Run("identity", func(t *testing.T) { identity(t, s, e) })
	t.Run("quota", func(t *testing.T) { quota(t, s, e) })
	t.Run("cluster", func(t *testing.T) { cluster(t, s, e) })
	t.Run("cluster id", func(t *testing.T) { clusterID(t, s) })
	t.Run("cluster credential", func(t *testing.T) { credential(t, s) })
	t.Run("owned", func(t *testing.T) { owned(t, s, e) })
	t.Run("present", func(t *testing.T) { present(t, s, e) })
	t.Run("refresh outside a job", func(t *testing.T) { refresh(t, s, e) })
	t.Run("environment", func(t *testing.T) { environment(t, s) })
	t.Run("errors name no identifier", func(t *testing.T) { noIdentifiers(t, s, e.all) })
}

// 1. ID is non-empty lower case; TerraformName is non-empty.
func names(t *testing.T, s Subject) {
	id := s.Provider.ID()
	if id == "" || id != strings.ToLower(id) || strings.ContainsFunc(id, unicode.IsSpace) {
		t.Errorf("ID = %q, want a non-empty lowercase word", id)
	}
	if s.Provider.TerraformName() == "" {
		t.Error("TerraformName is empty")
	}
}

// 2. IdentifierKeys accept Identifiers; a required key removed, or any
// key's value corrupted, is refused naming the key and not the value.
func identifierKeys(t *testing.T, s Subject, e *errs) {
	keys := s.Provider.IdentifierKeys()
	for _, ids := range []provider.Identifiers{s.Identifiers, s.Other} {
		if ids != nil {
			if err := e.keep(provider.CheckIdentifiers(keys, ids)); err != nil {
				t.Errorf("CheckIdentifiers refuses the subject's identifiers: %v", err)
			}
		}
	}
	for _, k := range keys {
		if _, ok := s.Identifiers[k.Name]; !ok && !k.Optional {
			t.Errorf("Identifiers lack the required key %s", k.Name)
		}
	}
	for _, k := range keys {
		value, ok := s.Identifiers[k.Name]
		if !ok {
			continue
		}
		if !k.Optional {
			refused(t, e, keys, without(s.Identifiers, k.Name), k.Name, value)
		}
		corrupt := value + " corrupt\n"
		refused(t, e, keys, with(s.Identifiers, k.Name, corrupt), k.Name, corrupt)
	}
}

func refused(t *testing.T, e *errs, keys []provider.Key, ids provider.Identifiers, key, value string) {
	t.Helper()
	err := e.keep(provider.CheckIdentifiers(keys, ids))
	if err == nil {
		t.Errorf("CheckIdentifiers accepts identifiers whose %s is missing or corrupt", key)
		return
	}
	if !strings.Contains(err.Error(), key) {
		t.Errorf("CheckIdentifiers = %v, want it to name %s", err, key)
	}
	if strings.Contains(err.Error(), strings.TrimSpace(value)) {
		t.Errorf("CheckIdentifiers = %v names the value of %s", err, key)
	}
}

// 3. VerifyIdentity passes on IdentityMatches, for Identifiers alone, and
// fails on IdentityDiffers.
func identity(t *testing.T, s Subject, e *errs) {
	s.Arrange(t, IdentityMatches)
	if err := e.keep(s.Provider.VerifyIdentity(t.Context(), s.Identifiers)); err != nil {
		t.Errorf("VerifyIdentity on %s = %v", IdentityMatches, err)
	}
	if s.Other != nil {
		if err := e.keep(s.Provider.VerifyIdentity(t.Context(), s.Other)); err == nil {
			t.Errorf("VerifyIdentity of the other account on %s passes", IdentityMatches)
		}
	}
	s.Arrange(t, IdentityDiffers)
	if err := e.keep(s.Provider.VerifyIdentity(t.Context(), s.Identifiers)); err == nil {
		t.Errorf("VerifyIdentity on %s passes", IdentityDiffers)
	}
}

// 4. AvailableVCPUs returns the staged headroom.
func quota(t *testing.T, s Subject, e *errs) {
	s.Arrange(t, QuotaKnown)
	n, err := s.Provider.AvailableVCPUs(t.Context(), s.Identifiers)
	if e.keep(err) != nil || n != Headroom {
		t.Errorf("AvailableVCPUs = %d, %v; want %d", n, err, Headroom)
	}
}

// 5. Cluster returns absent, not ready and ready for the three scenes, and
// any other failure is ErrUnavailable.
func cluster(t *testing.T, s Subject, e *errs) {
	for scene, want := range map[Scene]provider.ClusterState{
		ClusterAbsent: provider.ClusterAbsent, ClusterNotReady: provider.ClusterNotReady, ClusterReady: provider.ClusterReady,
	} {
		s.Arrange(t, scene)
		got, err := s.Provider.Cluster(t.Context(), s.Identifiers, ClusterName)
		if e.keep(err) != nil || got != want {
			t.Errorf("Cluster on %s = %s, %v; want %s", scene, got, err, want)
		}
	}
	s.Arrange(t, ClusterUnavailable)
	if _, err := s.Provider.Cluster(t.Context(), s.Identifiers, ClusterName); !errors.Is(e.keep(err), provider.ErrUnavailable) {
		t.Errorf("Cluster on %s = %v, want ErrUnavailable", ClusterUnavailable, err)
	}
}

// 6. ClusterID contains the cluster name and no whitespace.
func clusterID(t *testing.T, s Subject) {
	id := s.Provider.ClusterID(s.Identifiers, ClusterName)
	if !strings.Contains(id, ClusterName) || strings.ContainsFunc(id, unicode.IsSpace) {
		t.Errorf("ClusterID = %q, want the cluster name and no whitespace", id)
	}
}

// 7. ClusterCredential names a command and carries no token: kubectl runs
// the command for one on each connection.
func credential(t *testing.T, s Subject) {
	c := s.Provider.ClusterCredential(s.Identifiers, ClusterName)
	if c.Command == "" {
		t.Error("ClusterCredential names no command")
	}
	for _, a := range c.Args {
		lower := strings.ToLower(a)
		if strings.Contains(lower, "--token") || strings.Contains(lower, "token=") || strings.HasPrefix(a, "eyJ") {
			t.Errorf("ClusterCredential carries a token argument %q", a)
		}
	}
}

// 8. Owned returns nothing on OwnedNone, the owner's resources and no
// other owner's on OwnedSome, and ErrUnavailable with a nil slice on
// OwnedUnavailable.
func owned(t *testing.T, s Subject, e *errs) {
	s.Arrange(t, OwnedNone)
	got, err := s.Provider.Owned(t.Context(), s.Identifiers, Owner)
	if e.keep(err) != nil || len(got) != 0 {
		t.Errorf("Owned on %s = %v, %v; want none", OwnedNone, got, err)
	}
	s.Arrange(t, OwnedSome)
	got, err = s.Provider.Owned(t.Context(), s.Identifiers, Owner)
	if e.keep(err) != nil || len(got) == 0 {
		t.Errorf("Owned on %s = %v, %v; want the owner's resources", OwnedSome, got, err)
	}
	for _, r := range got {
		if r.Owner != Owner || r.Kind == "" || r.ID == "" {
			t.Errorf("Owned on %s returns %+v, want a kind, an ID and the owner %s", OwnedSome, r, Owner)
		}
	}
	s.Arrange(t, OwnedUnavailable)
	got, err = s.Provider.Owned(t.Context(), s.Identifiers, Owner)
	if !errors.Is(e.keep(err), provider.ErrUnavailable) || got != nil {
		t.Errorf("Owned on %s = %v, %v; want nil and ErrUnavailable", OwnedUnavailable, got, err)
	}
}

// 9. Present returns true, false and ErrUnavailable for the three scenes.
func present(t *testing.T, s Subject, e *errs) {
	for scene, want := range map[Scene]bool{PresentYes: true, PresentNo: false} {
		s.Arrange(t, scene)
		got, err := s.Provider.Present(t.Context(), s.Identifiers, s.Probe)
		if e.keep(err) != nil || got != want {
			t.Errorf("Present on %s = %t, %v; want %t", scene, got, err, want)
		}
	}
	s.Arrange(t, PresentUnavailable)
	if _, err := s.Provider.Present(t.Context(), s.Identifiers, s.Probe); !errors.Is(e.keep(err), provider.ErrUnavailable) {
		t.Errorf("Present on %s = %v, want ErrUnavailable", PresentUnavailable, err)
	}
}

// 10. Refresh succeeds twice in a row outside a job that may mint tokens.
func refresh(t *testing.T, s Subject, e *errs) {
	t.Setenv(ciidentity.RequestURLVariable, "")
	t.Setenv(ciidentity.RequestTokenVariable, "")
	if _, err := ciidentity.FromEnviron(os.Environ()); !errors.Is(err, ciidentity.ErrNoTokenEndpoint) {
		t.Fatalf("FromEnviron = %v, want ErrNoTokenEndpoint", err)
	}
	for i := range 2 {
		if err := e.keep(s.Provider.Refresh(t.Context())); err != nil {
			t.Errorf("Refresh %d = %v", i+1, err)
		}
	}
}

// 11. Environment never drops PATH and HOME.
func environment(t *testing.T, s Subject) {
	base := []string{"PATH=/usr/local/bin:/usr/bin:/bin", "HOME=/home/user", "LANG=C.UTF-8"}
	got := s.Provider.Environment(slices.Clone(base))
	for _, kv := range base[:2] {
		if !slices.Contains(got, kv) {
			t.Errorf("Environment = %q, want it to keep %s", got, kv)
		}
	}
}

// 12. No returned error contains any value of Identifiers or Other.
func noIdentifiers(t *testing.T, s Subject, all []error) {
	if len(all) == 0 {
		t.Fatal("the provider returned no error to check")
	}
	for _, err := range all {
		for _, ids := range []provider.Identifiers{s.Identifiers, s.Other} {
			for k, v := range ids {
				if v != "" && strings.Contains(err.Error(), v) {
					t.Errorf("an error names the value of %s: %v", k, err)
				}
			}
		}
	}
}

// RunReaper holds s, whose provider must be a provider.Reaper, to the
// reaper's contract: LabResources returns every owner's resources with
// Owner filled, Delete of a resource already gone succeeds, and Delete of
// a kind outside DeletionOrder fails.
func RunReaper(t *testing.T, s Subject) {
	t.Helper()
	r, ok := s.Provider.(provider.Reaper)
	if !ok {
		t.Fatalf("%T is not a provider.Reaper", s.Provider)
	}
	t.Run("every owner's resources", func(t *testing.T) {
		s.Arrange(t, OwnedSome)
		got, err := r.LabResources(t.Context(), s.Identifiers)
		if err != nil {
			t.Fatalf("LabResources = %v", err)
		}
		owners := map[string]bool{}
		for _, res := range got {
			if res.Owner == "" || res.Kind == "" || res.ID == "" {
				t.Errorf("LabResources returns %+v, want a kind, an ID and an owner", res)
			}
			owners[res.Owner] = true
		}
		if !owners[Owner] || !owners[OtherOwner] {
			t.Errorf("LabResources on %s returns the owners %v, want %s and %s", OwnedSome, owners, Owner, OtherOwner)
		}
	})
	t.Run("deletion order", func(t *testing.T) {
		if !slices.Contains(r.DeletionOrder(), s.Probe.Kind) {
			t.Errorf("DeletionOrder = %v lacks the probe's kind %s", r.DeletionOrder(), s.Probe.Kind)
		}
	})
	t.Run("delete of a resource already gone", func(t *testing.T) {
		s.Arrange(t, PresentNo)
		if err := r.Delete(t.Context(), s.Identifiers, s.Probe); err != nil {
			t.Errorf("Delete on %s = %v", PresentNo, err)
		}
	})
	t.Run("delete outside the deletion order", func(t *testing.T) {
		outside := s.Probe
		outside.Kind = "contract-kind-outside-the-deletion-order"
		if slices.Contains(r.DeletionOrder(), outside.Kind) {
			t.Fatalf("DeletionOrder holds %s", outside.Kind)
		}
		if err := r.Delete(t.Context(), s.Identifiers, outside); err == nil {
			t.Error("Delete of a kind outside DeletionOrder succeeds")
		}
	})
}

func with(ids provider.Identifiers, k, v string) provider.Identifiers {
	out := without(ids, k)
	out[k] = v
	return out
}

func without(ids provider.Identifiers, k string) provider.Identifiers {
	out := provider.Identifiers{}
	for key, value := range ids {
		if key != k {
			out[key] = value
		}
	}
	return out
}
