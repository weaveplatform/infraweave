package onboard

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Leftovers names the spaces below the run space, at any depth, whose
// names carry the gherkin feature scenario prefix, and none outside it or without it.
func TestUnitLeftoversNameThePrefixedSpacesBelowTheRunSpace(t *testing.T) {
	f := newFake(t)
	r := onboardRun(t, f)
	if r.err != nil {
		t.Fatal(r.err)
	}
	keyFile := KeyFile(r.dir, AccountAdmin)
	none, err := Leftovers(context.Background(), f.config(), keyFile, r.record.RunSpaceID)
	if err != nil || len(none) != 0 {
		t.Fatalf("a clean run space = %v, %v", none, err)
	}
	account := f.accounts[AccountSlug].id
	for name, parent := range map[string]string{
		"acc-0a1b2c3d-Team":  r.record.RunSpaceID,
		"acc-0a1b2c3d-Inner": "acc-0a1b2c3d-Team",
		"kept":               r.record.RunSpaceID,
		"acc-ffffffff-Top":   runSpaceParent,
	} {
		f.spaces[account+"/"+name] = &fakeSpace{account: account, parent: parent}
	}
	got, err := Leftovers(context.Background(), f.config(), keyFile, r.record.RunSpaceID)
	if want := []string{"space acc-0a1b2c3d-Inner", "space acc-0a1b2c3d-Team"}; err != nil || !slices.Equal(got, want) {
		t.Fatalf("leftovers = %v, %v; want %v", got, err, want)
	}
}

// A check that cannot look fails: a missing or malformed key file, a
// refused exchange and a refused listing each fail, naming no secret.
func TestUnitLeftoversFailWhenTheyCannotList(t *testing.T) {
	f := newFake(t)
	r := onboardRun(t, f)
	if r.err != nil {
		t.Fatal(r.err)
	}
	keyFile := KeyFile(r.dir, AccountAdmin)
	malformed := filepath.Join(t.TempDir(), "malformed.json")
	if err := os.WriteFile(malformed, []byte(`{"id":""}`), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, file := range map[string]string{"missing": filepath.Join(t.TempDir(), "absent.json"), "malformed": malformed} {
		if _, err := Leftovers(context.Background(), f.config(), file, r.record.RunSpaceID); !errors.Is(err, ErrKeyFile) {
			t.Errorf("a %s key file = %v", name, err)
		}
	}
	for request, step := range map[string]string{"POST /api/v1/auth/token": "leftover key exchange", "GET /api/v1/spaces": "leftover space list"} {
		f.fail[request] = http.StatusServiceUnavailable
		_, err := Leftovers(context.Background(), f.config(), keyFile, r.record.RunSpaceID)
		delete(f.fail, request)
		var refusal *Refused
		if !errors.As(err, &refusal) || refusal.Step != step || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%s refused = %v; want the step %q", request, err, step)
		}
	}
}

// below follows parents to the ancestor and stops on a cycle.
func TestUnitBelowStopsOnACycle(t *testing.T) {
	parent := map[string]string{"a": "b", "b": "a"}
	if below(parent, "a", "run") {
		t.Error("a cycle reached the run space")
	}
	if !below(map[string]string{"a": "b", "b": "run"}, "a", "run") {
		t.Error("a grandchild is not below the run space")
	}
}

// A stack or a context in the run space or below it keeps the run space
// from being deleted at teardown, so the check after each capability
// profile names those a gherkin feature scenario left there too.
func TestUnitLeftoversNameThePrefixedStacksAndContextsInOrBelowTheRunSpace(t *testing.T) {
	f := newFake(t)
	r := onboardRun(t, f)
	if r.err != nil {
		t.Fatal(r.err)
	}
	keyFile := KeyFile(r.dir, AccountAdmin)
	runSpace := r.record.RunSpaceID
	account := f.accounts[AccountSlug].id
	f.spaces[account+"/acc-0a1b2c3d-Team"] = &fakeSpace{account: account, parent: runSpace}
	f.addEntity(contextsRoute, AccountSlug, "acc-0a1b2c3d-fed-aws-server", runSpace)
	f.addEntity(contextsRoute, AccountSlug, "acc-0a1b2c3d-inner", "acc-0a1b2c3d-Team")
	f.addEntity(contextsRoute, AccountSlug, "kept", runSpace)
	f.addEntity(contextsRoute, AccountSlug, "acc-ffffffff-elsewhere", runSpaceParent)
	f.addEntity(stacksRoute, AccountSlug, "acc-0a1b2c3d-web", runSpace)
	f.addEntity(stacksRoute, AccountSlug, "acc-ffffffff-elsewhere", runSpaceParent)
	f.addEntity(azureRoute, AccountSlug, "fed-azure-worker-ungranted", runSpace)
	f.addEntity(awsRoute, AccountSlug, "acc-0a1b2c3d-role", "acc-0a1b2c3d-Team")
	got, err := Leftovers(context.Background(), f.config(), keyFile, runSpace)
	want := []string{
		"aws integration acc-0a1b2c3d-role", "azure integration fed-azure-worker-ungranted",
		"context acc-0a1b2c3d-fed-aws-server", "context acc-0a1b2c3d-inner", "space acc-0a1b2c3d-Team", "stack acc-0a1b2c3d-web",
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("leftovers = %v, %v; want %v", got, err, want)
	}
	for request, step := range map[string]string{"GET /api/v1/stacks": "leftover stack list", "GET /api/v1/contexts": "leftover context list"} {
		f.fail[request] = http.StatusServiceUnavailable
		_, err := Leftovers(context.Background(), f.config(), keyFile, runSpace)
		delete(f.fail, request)
		var refusal *Refused
		if !errors.As(err, &refusal) || refusal.Step != step {
			t.Errorf("%s refused = %v; want the step %q", request, err, step)
		}
	}
}
