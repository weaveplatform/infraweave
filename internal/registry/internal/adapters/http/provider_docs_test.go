package http_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/provider"
)

// packed is a base64-encoded gzipped tarball of entries, each with the
// content of its header's Size in x bytes unless contents names it.
func packed(entries []tar.Header, contents map[string]string) string {
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	for _, h := range entries {
		content, ok := contents[h.Name]
		if !ok {
			content = strings.Repeat("x", int(h.Size))
		}
		h.Size, h.Mode = int64(len(content)), 0o644
		_ = tw.WriteHeader(&h)
		_, _ = tw.Write([]byte(content))
	}
	_, _ = tw.Close(), zw.Close()
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

// archiveOf is an archive of the one file name.
func archiveOf(name, content string) string {
	return packed([]tar.Header{{Typeflag: tar.TypeReg, Name: name}}, map[string]string{name: content})
}

// TestUnitProviderVersionDocs checks what a documentation upload keeps and
// answers: directories skipped, a leading ./ dropped from each key, the
// first overview by key as the overview, the replaced files' objects
// deleted; and that an overview whose object is gone reads empty while the
// version still lists it, and answers 404 when asked for by its key.
func TestUnitProviderVersionDocs(t *testing.T) {
	t.Parallel()
	ctx := signedIn(t)
	v, id := drafted(t, &faults{}, false)
	got, err := v.document(ctx, id, packed([]tar.Header{
		{Typeflag: tar.TypeDir, Name: "./"},
		{Typeflag: tar.TypeDir, Name: "./docs/"},
		{Typeflag: tar.TypeReg, Name: "./docs/index.md"},
		{Typeflag: tar.TypeReg, Name: "./docs/resources/widget.md", Size: 3},
	}, map[string]string{"./docs/index.md": "unsigned"}))
	if err != nil {
		t.Fatal(err)
	}
	if want := []api.TerraformProviderDoc{
		{Key: "docs/index.md", Filename: "index.md", Type: api.TerraformProviderDocTypeOVERVIEW},
		{Key: "docs/resources/widget.md", Filename: "widget.md", Type: api.TerraformProviderDocTypeRESOURCE},
	}; !slices.Equal(got.Docs.Files, want) || got.Docs.OverviewContent != "unsigned" {
		t.Errorf("the documentation is %+v, want %+v and its overview", got.Docs, want)
	}
	first := []string{v.store.docs[0].Object, v.store.docs[1].Object}
	if _, err := v.document(ctx, id, archiveOf("index.md", "unsigned")); err != nil || !slices.Equal(v.files.deleted, first) {
		t.Errorf("a second upload = %v, deleting %v; want the first files %v", err, v.files.deleted, first)
	}

	v.files.unreadable = true
	read, err := v.srv.TerraformProviderVersion(ctx, api.TerraformProviderVersionRequestObject{
		TerraformProviderId: "widgets", Params: api.TerraformProviderVersionParams{Number: "1.0.0"},
	})
	if err != nil {
		t.Fatal(err)
	}
	docs := read.(api.TerraformProviderVersion200JSONResponse).Body.Docs
	if len(docs.Files) != 1 || docs.OverviewContent != "" {
		t.Errorf("with the overview's object gone, the documentation is %+v, want it listed with no content", docs)
	}
	if _, err := v.content(ctx, id, "index.md"); status(err) != http.StatusNotFound {
		t.Errorf("a file whose object is gone = %v, want 404", err)
	}
}

// TestUnitProviderVersionDocsRefused checks each archive an upload
// refuses, at /archive and naming what broke, and that a refusal, or a
// file the object store does not take, leaves the version's documentation.
func TestUnitProviderVersionDocsRefused(t *testing.T) {
	t.Parallel()
	ctx := signedIn(t)
	v, id := drafted(t, &faults{}, false)
	if _, err := v.document(ctx, id, archiveOf("docs/index.md", "unsigned")); err != nil {
		t.Fatal(err)
	}
	kept := slices.Clone(v.store.docs)
	file := func(name string, size int64) tar.Header {
		return tar.Header{Typeflag: tar.TypeReg, Name: name, Size: size}
	}
	many := make([]tar.Header, 0, provider.MaxDocsFiles+1)
	for i := range provider.MaxDocsFiles + 1 {
		many = append(many, file(fmt.Sprintf("docs/%d.md", i), 1))
	}
	whole, err := base64.StdEncoding.DecodeString(archiveOf("docs/index.md", "x"))
	if err != nil {
		t.Fatal(err)
	}
	damaged := slices.Clone(whole)
	damaged[len(damaged)-8] ^= 0xff
	// A gzip member of 16 MiB of zeros, the end of a tarball, repeated past
	// the longest tarball read.
	var zeros bytes.Buffer
	zw := gzip.NewWriter(&zeros)
	_, _ = zw.Write(make([]byte, 16<<20))
	_ = zw.Close()
	for name, c := range map[string]struct{ archive, want string }{
		"not base64":        {"not base64!", "not base64"},
		"not gzip":          {base64.StdEncoding.EncodeToString([]byte("plain text")), "not a gzipped tarball"},
		"cut short":         {base64.StdEncoding.EncodeToString(whole[:len(whole)/2]), "not a gzipped tarball"},
		"damaged":           {base64.StdEncoding.EncodeToString(damaged), "not a gzipped tarball"},
		"too many files":    {packed(many, nil), "more than 1000 files"},
		"a file too large":  {packed([]tar.Header{file("docs/large.md", provider.MaxDocSize+1)}, nil), "docs/large.md"},
		"outside":           {archiveOf("../outside.md", "x"), "../outside.md"},
		"absolute":          {archiveOf("/etc/index.md", "x"), "/etc/index.md"},
		"a long path":       {archiveOf(strings.Repeat("a", 1025), "x"), "over 1024 bytes"},
		"a symbolic link":   {packed([]tar.Header{{Typeflag: tar.TypeSymlink, Name: "docs/link.md", Linkname: "index.md"}}, nil), "docs/link.md"},
		"a repeated path":   {packed([]tar.Header{file("docs/a.md", 1), file("./docs/a.md", 2)}, nil), "more than once"},
		"not UTF-8":         {archiveOf("docs/latin.md", "caf\xe9"), "docs/latin.md"},
		"a long decompress": {base64.StdEncoding.EncodeToString(bytes.Repeat(zeros.Bytes(), 64)), "decompresses to more than"},
	} {
		_, err := v.document(ctx, id, c.archive)
		if !refusedAt(err, "/archive") || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s = %v, want a refusal at /archive saying %q", name, err, c.want)
		}
	}
	if _, err := v.document(ctx, id, base64.StdEncoding.EncodeToString(make([]byte, 4<<20+1))); status(err) != http.StatusRequestEntityTooLarge {
		t.Errorf("an archive a byte over the limit = %v, want 413", err)
	}
	v.files.putFails = true
	if _, err := v.document(ctx, id, archiveOf("README.md", "x")); err == nil {
		t.Error("an upload whose file the object store refused answered no error")
	}
	if !slices.Equal(v.store.docs, kept) {
		t.Errorf("after the refusals the documentation is %+v, want %+v", v.store.docs, kept)
	}
}

// TestUnitProviderVersionDocsNoStore checks that with no object store an
// upload and a content read answer as unavailable, not as absent.
func TestUnitProviderVersionDocsNoStore(t *testing.T) {
	t.Parallel()
	f := &faults{}
	svc := provider.NewVersions(provider.VersionDeps{
		Store: &providerVersions{f: f, docs: []port.ProviderDoc{{Key: "index.md"}}}, DB: db{}, MaxDocs: 1,
	})
	for name, call := range map[string]func(context.Context, kernel.AccountID, kernel.ULID, string) error{
		"UploadDocs": func(ctx context.Context, a kernel.AccountID, id kernel.ULID, s string) error {
			_, err := svc.UploadDocs(ctx, kernel.Principal{AccountID: a, Source: "api", Identity: "admin"}, id, s)
			return err //nolint:wrapcheck // the service's answer
		},
		"DocContent": func(ctx context.Context, a kernel.AccountID, id kernel.ULID, s string) error {
			_, err := svc.DocContent(ctx, a, id, s)
			return err //nolint:wrapcheck // the service's answer
		},
	} {
		if err := call(t.Context(), kernel.NewAccountID(), kernel.NewULID(), "index.md"); !errors.Is(err, kernel.ErrUnavailable) {
			t.Errorf("%s with no object store = %v, want kernel.ErrUnavailable", name, err)
		}
	}
}
