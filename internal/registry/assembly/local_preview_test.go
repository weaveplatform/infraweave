package assembly

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// previewConfig names three test cases: b waits on a, c on nothing.
const previewConfig = `tests:
  - name: a
    id: a
  - name: b
    id: b
    depends_on: [a]
  - name: c
    id: c
`

// tarball is a gzipped tarball of files, path to content.
func tarball(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	for _, name := range slices.Sorted(func(yield func(string) bool) {
		for k := range files {
			if !yield(k) {
				return
			}
		}
	}) {
		body := files[name]
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// upload declares module's local workspace of archive, as the runs domain
// declares one, and, with put, writes it where its signed PUT would.
func (h testRunHarness) upload(t *testing.T, module kernel.ULID, archive []byte, put bool) kernel.ULID {
	t.Helper()
	id := kernel.NewULID()
	key := fmt.Sprintf("%s/%s/%s", h.acct, module, id)
	sum := sha256.Sum256(archive)
	if err := h.objects.Begin(t.Context(), objectstore.Uploads, key, int64(len(archive)), sum[:]); err != nil {
		t.Fatal(err)
	}
	if put {
		if _, err := h.raw.Put(t.Context(), objectstore.Uploads, key, bytes.NewReader(archive), int64(len(archive))); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

// previewable turns the harness's module's local preview on or off.
func (h testRunHarness) previewable(t *testing.T, on bool) {
	t.Helper()
	if _, err := h.db.Exec(t.Context(), `UPDATE modules SET local_preview_enabled = $3 WHERE account_id = $1 AND id = $2`,
		h.acct, h.module, on); err != nil {
		t.Fatal(err)
	}
}

// TestAccAProposedLocalWorkspaceStartsTheModulesTestRuns checks that a
// proposal on a module's uploaded workspace starts the cases its file
// names as TESTING runs on the upload, in depends_on order, and creates
// no version; that testIds narrows the cases, one the file lacks naming
// none; and that a proposal on another module's upload, an upload never
// put, an unknown one, a module without local preview or a disabled
// module starts nothing.
//
// ref: report 15 § 5.1, § 5.2
// ref: capture C354
func TestAccAProposedLocalWorkspaceStartsTheModulesTestRuns(t *testing.T) {
	h := newTestRunHarness(t, "")
	h.previewable(t, true)
	archive := tarball(t, map[string]string{"network/main.tf": "terraform {}\n", "network/.infraweave/config.yml": previewConfig})
	up := h.upload(t, h.module, archive, true)
	runs, err := h.d.Modules().ProposeWorkspace(t.Context(), by(h.acct, "alice"), h.module, up.String(), nil, "alice")
	if err != nil {
		t.Fatalf("ProposeWorkspace = %v", err)
	}
	if got := h.runs.titles(); len(runs) != 2 || !reflect.DeepEqual(got, []string{"a", "c"}) {
		t.Fatalf("the proposal started %v as %d runs, want a and c", got, len(runs))
	}
	key := fmt.Sprintf("%s/%s/%s", h.acct, h.module, up)
	for _, r := range h.runs.got {
		if r.Type != kernel.RunTypeTesting || r.Module == nil || r.Module.ID != h.module ||
			r.LocalWorkspace != key || r.TriggeredBy != "alice" || r.Commit.Hash == "" || r.Commit.Branch != "main" {
			t.Errorf("the run %q was asked as %+v, want a TESTING run of the module on %s", r.Title, r, key)
		}
	}
	a := h.runs.byTitle(t, "a")
	h.end(t, a, kernel.RunStateFinished, "", false)
	if got := h.runs.titles(); !reflect.DeepEqual(got, []string{"a", "c", "b"}) {
		t.Errorf("once a passed the runs are %v, want b started after a and c", got)
	}
	vs, _, err := h.d.ver.Versions(t.Context(), h.acct, h.module, version.Page{Limit: 10, IncludeFailed: true})
	if err != nil || len(vs) != 0 {
		t.Errorf("the module's versions are %v, %v, want none", vs, err)
	}

	again := h.upload(t, h.module, archive, true)
	runs, err = h.d.Modules().ProposeWorkspace(t.Context(), by(h.acct, "alice"), h.module, again.String(), []string{"c", "z"}, "alice")
	if err != nil || len(runs) != 1 || h.runs.got[len(h.runs.got)-1].Title != "c" {
		t.Errorf("a proposal of c and z started %d runs, %v, want c alone", len(runs), err)
	}

	other := kernel.NewULID()
	refused := map[string]string{
		"another module's upload": h.upload(t, other, archive, true).String(),
		"an upload never put":     h.upload(t, h.module, archive, false).String(),
		"an unknown upload":       kernel.NewULID().String(),
		"no ULID":                 "nope",
	}
	for name, id := range refused {
		before := len(h.runs.got)
		_, err := h.d.Modules().ProposeWorkspace(t.Context(), by(h.acct, "alice"), h.module, id, nil, "alice")
		inv, ok := errors.AsType[*kernel.Invalid](err)
		if !ok || len(inv.Errors) != 1 || inv.Errors[0].Pointer != "/workspace" || len(h.runs.got) != before {
			t.Errorf("%s: %v, want a refusal at /workspace and no run", name, err)
		}
	}

	h.previewable(t, false)
	before := len(h.runs.got)
	if _, err := h.d.Modules().
		ProposeWorkspace(t.Context(), by(h.acct, "alice"), h.module, h.upload(t, h.module, archive, true).String(), nil, "alice"); !errors.Is(err, registryapi.ErrLocalPreview) ||
		len(h.runs.got) != before {
		t.Errorf("a module without local preview: %v, want ErrLocalPreview and no run", err)
	}
	h.previewable(t, true)
	if _, err := h.d.svc.SetDisabled(t.Context(), by(h.acct, "alice"), "terraform-aws-vpc", true); err != nil {
		t.Fatal(err)
	}
	if _, err := h.d.Modules().
		ProposeWorkspace(t.Context(), by(h.acct, "alice"), h.module, h.upload(t, h.module, archive, true).String(), nil, "alice"); !errors.Is(err, registryapi.ErrModuleDisabled) ||
		len(h.runs.got) != before {
		t.Errorf("a disabled module: %v, want ErrModuleDisabled and no run", err)
	}
}

// TestAccAProposedLocalWorkspaceWithNoTestsStartsNothing checks that a
// workspace whose file names no test case answers no run.
func TestAccAProposedLocalWorkspaceWithNoTestsStartsNothing(t *testing.T) {
	h := newTestRunHarness(t, "")
	h.previewable(t, true)
	up := h.upload(t, h.module, tarball(t, map[string]string{"network/main.tf": "terraform {}\n"}), true)
	runs, err := h.d.Modules().ProposeWorkspace(t.Context(), by(h.acct, "alice"), h.module, up.String(), nil, "alice")
	if err != nil || len(runs) != 0 || len(h.runs.got) != 0 {
		t.Errorf("ProposeWorkspace = %v, %v, want no run", runs, err)
	}
}
