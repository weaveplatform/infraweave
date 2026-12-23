package assembly

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"slices"
	"sync"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
)

// document uploads files, each with its name as its content, as version
// id's documentation.
func (h uploadsHarness) document(t *testing.T, id string, files ...string) {
	t.Helper()
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	for _, f := range files {
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: f, Mode: 0o644, Size: int64(len(f))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(f)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := h.d.API().TerraformProviderVersionUploadDocs(h.ctx, api.TerraformProviderVersionUploadDocsRequestObject{
		TerraformProviderVersionId: id,
		Body:                       &api.TerraformProviderVersionUploadDocsRequest{Archive: base64.StdEncoding.EncodeToString(b.Bytes())},
	}); err != nil {
		t.Errorf("upload the documentation %q: %v", files, err)
	}
}

// docsObjects are the object keys of version number's documentation.
func (h uploadsHarness) docsObjects(t *testing.T, number string) []string {
	t.Helper()
	var keys []string
	if err := h.db.QueryRow(t.Context(), `SELECT coalesce(array_agg(d.object_key), '{}')
		FROM provider_version_docs d JOIN provider_versions v ON v.id = d.version_id
		WHERE v.account_id = $1 AND v.number = $2`, h.acct, number).Scan(&keys); err != nil {
		t.Fatal(err)
	}
	return keys
}

// live checks that each of keys is live in the modules store or that none
// is.
func (h uploadsHarness) live(t *testing.T, when string, want bool, keys []string) {
	t.Helper()
	for _, k := range keys {
		if got, err := h.objects.Live(t.Context(), objectstore.Modules, k); err != nil || got != want {
			t.Errorf("%s, Live(%s) = %t, %v; want %t", when, k, got, err, want)
		}
	}
}

// TestAccProviderDocsObjects follows the objects of a version's
// documentation: live while the version has them, and no longer once
// another upload replaces them, the version is deleted or its provider is.
//
// ref: decision 0014 § "Documentation", § "Storage"
func TestAccProviderDocsObjects(t *testing.T) {
	h := newUploadsHarness(t, DefaultSettings())
	id, err := h.create(t, "1.2.0")
	if err != nil {
		t.Fatal(err)
	}
	h.document(t, id, "docs/index.md", "docs/resources/widget.md")
	first := h.docsObjects(t, "1.2.0")
	if len(first) != 2 {
		t.Fatalf("the documentation has the objects %v, want 2", first)
	}
	h.live(t, "after the upload", true, first)

	// Uploads at once each answer, and one set is left.
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() { h.document(t, id, "docs/index.md") })
	}
	wg.Wait()
	second := h.docsObjects(t, "1.2.0")
	if len(second) != 1 || slices.Contains(first, second[0]) {
		t.Fatalf("after more uploads the documentation has the objects %v, want 1 new one", second)
	}
	h.live(t, "after more uploads", false, first)
	h.live(t, "after more uploads", true, second)

	if _, err := h.d.API().TerraformProviderVersionDelete(h.ctx, api.TerraformProviderVersionDeleteRequestObject{
		TerraformProviderVersionId: id,
	}); err != nil {
		t.Fatal(err)
	}
	h.live(t, "after the version's delete", false, second)

	if id, err = h.create(t, "1.3.0"); err != nil {
		t.Fatal(err)
	}
	h.document(t, id, "docs/index.md")
	third := h.docsObjects(t, "1.3.0")
	h.live(t, "after another version's upload", true, third)
	if _, err := h.d.API().TerraformProviderDelete(h.ctx, api.TerraformProviderDeleteRequestObject{
		TerraformProviderId: "widgets",
	}); err != nil {
		t.Fatal(err)
	}
	h.live(t, "after the provider's delete", false, third)
}
