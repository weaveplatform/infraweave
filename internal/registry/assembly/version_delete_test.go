package assembly

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// active releases version n of the harness's module and runs its
// archive job, so it is ACTIVE.
func (h archiveHarness) active(t *testing.T, n string) registryapi.Version {
	t.Helper()
	v := h.release(t, n)
	r := h.archiveJob(t)
	if err := r.Handler(t.Context(), h.claim(t, r)); err != nil {
		t.Fatalf("the archive job of %s = %v", n, err)
	}
	if got := h.state(t, v.ID).State; got != version.StateActive {
		t.Fatalf("version %s is %s, want ACTIVE", n, got)
	}
	return v
}

// deletions are the keys of the modules store that queued blob.delete
// jobs remove.
func (h archiveHarness) deletions(t *testing.T) []string {
	t.Helper()
	jobs, err := h.q.Claim(t.Context(), queue.Maintenance, []string{"blob.delete"}, 100, time.Minute, "test")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, j := range jobs {
		var p struct {
			Store string `json:"store"`
			Key   string `json:"key"`
		}
		if err := json.Unmarshal(j.Payload, &p); err != nil {
			t.Fatal(err)
		}
		if p.Store == string(objectstore.Modules) {
			out = append(out, p.Key)
		}
	}
	return out
}

// gone checks that version id can no longer be read and that no object
// is live at its archive's key.
func (h archiveHarness) gone(t *testing.T, id kernel.ULID) {
	t.Helper()
	if _, err := h.d.ver.Version(t.Context(), h.acct, h.module, id); !errors.Is(err, version.ErrNotFound) {
		t.Errorf("reading the deleted version %s = %v, want ErrNotFound", id, err)
	}
	if live, err := h.objects.Live(t.Context(), objectstore.Modules, h.key(id)); err != nil || live {
		t.Errorf("Live(%s) = %t, %v; want no live archive", h.key(id), live, err)
	}
}

// TestAccDeletingAModuleDeletesItsVersionsAndArchives checks that a
// module with versions is deleted, and that its ACTIVE versions, yanked
// or not, and its FAILED one go with it, each archive with its version.
//
// ref: decision 0014 § "Storage"; Spacelift as observed, 2026-12-19
func TestAccDeletingAModuleDeletesItsVersionsAndArchives(t *testing.T) {
	h := newArchiveHarness(t, "network", fstest.MapFS{
		"network/main.tf": {Data: []byte("variable \"cidr\" {}\n")},
	}, DefaultSettings())
	first := h.active(t, "0.1.0")
	yanked := h.active(t, "0.2.0")
	if _, err := h.d.ver.Yank(t.Context(), by(h.acct, "someone"), h.module, yanked.ID, nil); err != nil {
		t.Fatal(err)
	}
	h.src.treeErr = registryapi.ErrTooLarge
	failed := h.release(t, "0.3.0")
	r := h.archiveJob(t)
	if err := r.Handler(t.Context(), h.claim(t, r)); err != nil {
		t.Fatalf("the archive job of 0.3.0 = %v", err)
	}
	if got := h.state(t, failed.ID).State; got != version.StateFailed {
		t.Fatalf("0.3.0 is %s, want FAILED", got)
	}
	m, err := h.d.svc.Delete(t.Context(), by(h.acct, "alice"), "terraform-aws-vpc", kernel.Expect{})
	if err != nil {
		t.Fatalf("deleting the module with versions = %v", err)
	}
	if m.ID != h.module {
		t.Errorf("Delete answered module %s, want %s", m.ID, h.module)
	}
	for _, v := range []registryapi.Version{first, yanked, failed} {
		h.gone(t, v.ID)
	}
	keys := h.deletions(t)
	slices.Sort(keys)
	want := []string{h.key(first.ID), h.key(yanked.ID)}
	slices.Sort(want)
	if !slices.Equal(keys, want) {
		t.Errorf("blob.delete removes %v, want the two archives %v", keys, want)
	}
}

// TestAccDeletingAModuleVersionDeletesItsArchive checks that deleting an
// ACTIVE version, yanked or not, answers it as it was, removes it and
// its archive, and frees its number, from another commit too.
//
// ref: decision 0014 § "Module versions", "Storage"; Spacelift as observed, 2026-12-19
func TestAccDeletingAModuleVersionDeletesItsArchive(t *testing.T) {
	h := newArchiveHarness(t, "network", fstest.MapFS{
		"network/main.tf": {Data: []byte("variable \"cidr\" {}\n")},
	}, DefaultSettings())
	v := h.active(t, "0.1.0")
	got, err := h.d.Modules().DeleteVersion(t.Context(), by(h.acct, "alice"), h.module, v.ID)
	if err != nil {
		t.Fatalf("DeleteVersion = %v", err)
	}
	if got.ID != v.ID || got.Number != "0.1.0" || got.State != string(version.StateActive) {
		t.Errorf("DeleteVersion answered %+v, want the ACTIVE 0.1.0", got)
	}
	h.gone(t, v.ID)
	if keys := h.deletions(t); !slices.Contains(keys, h.key(v.ID)) {
		t.Errorf("blob.delete removes %v, want %s among them", keys, h.key(v.ID))
	}
	if _, err := h.d.Modules().DeleteVersion(t.Context(), by(h.acct, "alice"), h.module, v.ID); !errors.Is(err, registryapi.ErrNoVersion) {
		t.Errorf("a second DeleteVersion = %v, want ErrNoVersion", err)
	}
	other := "fedcba9876543210fedcba9876543210fedcba98"
	again, err := h.d.Modules().CreateVersion(t.Context(), registryapi.NewVersion{
		Account: h.acct, Module: h.module, Number: "0.1.0", CommitSHA: other,
	})
	if err != nil {
		t.Fatalf("releasing the freed 0.1.0 from another commit = %v", err)
	}
	if again.ID == v.ID || again.Commit.Hash != other {
		t.Errorf("the second 0.1.0 is %+v, want a new version at %s", again, other)
	}
	r := h.archiveJob(t)
	if err := r.Handler(t.Context(), h.claim(t, r)); err != nil {
		t.Fatalf("the archive job of the second 0.1.0 = %v", err)
	}

	yanked := h.active(t, "0.2.0")
	if _, err := h.d.ver.Yank(t.Context(), by(h.acct, "someone"), h.module, yanked.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := h.d.Modules().DeleteVersion(t.Context(), by(h.acct, "alice"), h.module, yanked.ID); err != nil {
		t.Fatalf("deleting the yanked 0.2.0 = %v", err)
	}
	h.gone(t, yanked.ID)
	if keys := h.deletions(t); !slices.Contains(keys, h.key(yanked.ID)) {
		t.Errorf("blob.delete removes %v, want %s among them", keys, h.key(yanked.ID))
	}
}

// by is the member login of acct, as a request names them.
func by(acct kernel.AccountID, login string) kernel.Principal {
	return kernel.Principal{AccountID: acct, Login: login, Source: "okta", Identity: "alice"}
}
