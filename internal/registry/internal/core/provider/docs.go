package provider

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"unicode/utf8"

	"golang.org/x/sync/errgroup"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
)

// DocType is the kind of a documentation file, as the API names it.
type DocType string

// The kinds of documentation file. ClassifyDoc decides a file's.
const (
	DocUnknown    DocType = "UNKNOWN"
	DocOverview   DocType = "OVERVIEW"
	DocResource   DocType = "RESOURCE"
	DocDataSource DocType = "DATA_SOURCE"
)

// overviewFile, at the archive's root or in docsDir, is a version's overview.
const (
	overviewFile = "index.md"
	docsDir      = "docs"
)

// docDirs are the directories a provider's repository keeps its
// documentation in, each with the type of the files directly in it.
//
// ref: decision 0014 § "Documentation"; C137
var docDirs = map[string]DocType{
	"resources":         DocResource,
	"docs/resources":    DocResource,
	"website/docs/r":    DocResource,
	"data-sources":      DocDataSource,
	"docs/data-sources": DocDataSource,
	"website/docs/d":    DocDataSource,
}

// ClassifyDoc is the type of the documentation file at name in its
// archive, decided by its path alone.
func ClassifyDoc(name string) DocType {
	name = docKey(name)
	if name == overviewFile || name == docsDir+"/"+overviewFile {
		return DocOverview
	}
	if t, ok := docDirs[path.Dir(name)]; ok {
		return t
	}
	return DocUnknown
}

// docKey is the key of the archive entry name: its path without the ./
// that tar -C dir . puts before every entry.
func docKey(name string) string { return strings.TrimPrefix(name, "./") }

// The bounds of a documentation archive beside its own size. The first two
// bound what decompressing one yields, whatever its ratio.
//
// ref: decision 0014 § "Settings"
const (
	MaxDocsFiles = 1000
	MaxDocSize   = 1 << 20
	// maxDocKey bounds a file's path, in bytes, so it fits the index of the
	// table's primary key.
	maxDocKey = 1024
	// maxDocsStream bounds the whole decompressed tarball: every file at its
	// largest, with room for its headers and padding, so an archive of
	// directories or trailing bytes alone cannot decompress without end.
	maxDocsStream = MaxDocsFiles * (MaxDocSize + 8<<10)
)

// DocsTooLarge refuses a documentation archive over Limit bytes.
type DocsTooLarge struct{ Limit int64 }

func (e *DocsTooLarge) Error() string {
	return fmt.Sprintf("the documentation archive is over %d bytes", e.Limit)
}

// refuseDocs is the refusal of a documentation archive at its member.
func refuseDocs(reason, format string, args ...any) error {
	message := fmt.Sprintf(format, args...)
	return &kernel.Invalid{Detail: message, Errors: []kernel.FieldError{{
		Pointer: "/archive", Reason: reason, Message: message,
	}}}
}

// errDocsStream ends reading a tarball that decompresses past
// maxDocsStream.
var errDocsStream = errors.New("the tarball is too long")

// boundedReader reads r and answers errDocsStream past left bytes.
type boundedReader struct {
	r    io.Reader
	left int64
}

func (b *boundedReader) Read(p []byte) (int, error) {
	if b.left <= 0 {
		return 0, errDocsStream
	}
	n, err := b.r.Read(p[:min(int64(len(p)), b.left)])
	b.left -= int64(n)
	return n, err //nolint:wrapcheck // io.EOF passes as it is
}

// eachDoc calls each with every regular file of the gzipped tarball b, in
// its order, and answers the refusal of the first entry that breaks a
// bound, so decompression stops there. Directories are skipped.
func eachDoc(b []byte, each func(key string, content []byte) error) error {
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return refuseDocs(kernel.ReasonRule, "The archive is not a gzipped tarball: %v.", err)
	}
	stream := &boundedReader{r: zr, left: maxDocsStream}
	tr := tar.NewReader(stream)
	seen := map[string]bool{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return refuseStream(err)
		}
		if h.Typeflag == tar.TypeDir || h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		key := docKey(h.Name)
		if err := checkDoc(key, h, len(seen), seen[key]); err != nil {
			return err
		}
		seen[key] = true
		content, err := io.ReadAll(io.LimitReader(tr, MaxDocSize))
		if err != nil {
			return refuseStream(err)
		}
		if !utf8.Valid(content) {
			return refuseDocs(kernel.ReasonRule, "The file %q is not valid UTF-8.", key)
		}
		if err := each(key, content); err != nil {
			return err
		}
	}
	// The gzip checksum follows the last byte, so a damaged archive is
	// known only once it is read to its end.
	if _, err := io.Copy(io.Discard, stream); err != nil {
		return refuseStream(err)
	}
	return nil
}

// refuseStream is the refusal of a tarball whose reading ended in err.
func refuseStream(err error) error {
	if errors.Is(err, errDocsStream) {
		return refuseDocs(kernel.ReasonMaximum, "The archive decompresses to more than %d bytes.", int64(maxDocsStream))
	}
	return refuseDocs(kernel.ReasonRule, "The archive is not a gzipped tarball: %v.", err)
}

// checkDoc refuses the entry h, whose key is key, after files regular
// files, repeated telling whether one of them has its key: one that is no
// regular file, whose path leaves the archive or is not in its shortest
// form, or that passes a bound.
func checkDoc(key string, h *tar.Header, files int, repeated bool) error {
	switch {
	case h.Typeflag != tar.TypeReg:
		return refuseDocs(kernel.ReasonRule, "The entry %q is not a regular file.", h.Name)
	case !fs.ValidPath(key):
		return refuseDocs(kernel.ReasonRule, "The path %q is not a relative path inside the archive.", h.Name)
	case len(key) > maxDocKey:
		return refuseDocs(kernel.ReasonMaximum, "The path %q is over %d bytes.", key, maxDocKey)
	case repeated:
		return refuseDocs(kernel.ReasonDuplicate, "The archive holds %q more than once.", key)
	case files == MaxDocsFiles:
		return refuseDocs(kernel.ReasonMaximum, "The archive holds more than %d files.", MaxDocsFiles)
	case h.Size > MaxDocSize:
		return refuseDocs(kernel.ReasonMaximum, "The file %q is over %d bytes.", key, MaxDocSize)
	}
	return nil
}

// docsUploads is how many of an archive's files are written to the object
// store at once.
const docsUploads = 16

// UploadDocs replaces the documentation of p's account's version id with the
// files of archive, a base64-encoded gzipped tarball, whatever the
// version's status. The archive is read twice, so nothing is written
// before all of it has passed and no more than docsUploads files are held
// at once. The route has decided the action that gates the upload on the
// version's provider's space.
//
// The files are written outside the transaction, each under a key of its
// own, and committed by it: a replacement that fails leaves the prior
// documentation, and its own files to blob.expire.
//
// ref: Spacelift's request docs, "Upload Version Docs"; decision 0014 § "Documentation"; C137; C138
func (s *Versions) UploadDocs(ctx context.Context, p kernel.Principal, id kernel.ULID, archive string) (port.ProviderVersion, error) {
	if s.objects == nil {
		return port.ProviderVersion{}, fmt.Errorf("%w: no object store takes provider version files", kernel.ErrUnavailable)
	}
	if _, err := s.version(ctx, p.AccountID, id, port.NoLock); err != nil {
		return port.ProviderVersion{}, err
	}
	b, err := base64.StdEncoding.DecodeString(archive)
	if err != nil {
		return port.ProviderVersion{}, refuseDocs(kernel.ReasonRule, "The archive is not base64: %v.", err)
	}
	if int64(len(b)) > s.maxDocs {
		return port.ProviderVersion{}, &DocsTooLarge{Limit: s.maxDocs}
	}
	if err := eachDoc(b, func(string, []byte) error { return nil }); err != nil {
		return port.ProviderVersion{}, err
	}
	docs, err := s.putDocs(ctx, p.AccountID, id, b)
	if err != nil {
		return port.ProviderVersion{}, err
	}
	var out port.ProviderVersion
	err = tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		v, err := s.version(ctx, p.AccountID, id, port.Update)
		if err != nil {
			return err
		}
		replaced, err := s.store.ReplaceDocs(ctx, p.AccountID, id, docs)
		if err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		for _, d := range docs {
			if err := s.objects.Commit(ctx, objectstore.Modules, d.Object); err != nil {
				return err //nolint:wrapcheck // the objects name the key
			}
		}
		if err := s.forget(ctx, replaced); err != nil {
			return err
		}
		prior := v.Version
		v.Version, v.UpdatedAt = v.Version+1, s.now()
		out = v
		if err := s.store.WriteProviderVersion(ctx, v, prior); err != nil {
			return err //nolint:wrapcheck
		}
		return audit.Change(ctx, p, audit.TerraformProviderVersionUploadDocs, versionResource(v), resource(v.Provider)) //nolint:wrapcheck // the trail names the write
	})
	return out, err //nolint:wrapcheck // each step in the transaction names itself
}

// putDocs writes each file of the tarball b, which has passed, to the
// modules store beneath the version's prefix and answers their rows.
func (s *Versions) putDocs(ctx context.Context, acct kernel.AccountID, id kernel.ULID, b []byte) ([]port.ProviderDoc, error) {
	var docs []port.ProviderDoc
	g, gctx := errgroup.WithContext(ctx)
	g.SetLimit(docsUploads)
	err := eachDoc(b, func(key string, content []byte) error {
		d := port.ProviderDoc{
			Key: key, Filename: path.Base(key), Type: string(ClassifyDoc(key)), Size: int64(len(content)),
			Object: objectKey(acct, id),
		}
		docs = append(docs, d)
		g.Go(func() error {
			_, err := s.objects.Put(gctx, objectstore.Modules, d.Object, bytes.NewReader(content), d.Size)
			return err //nolint:wrapcheck // the objects name the key
		})
		return gctx.Err() //nolint:wrapcheck // Wait answers the write that failed
	})
	if werr := g.Wait(); werr != nil {
		return nil, werr //nolint:wrapcheck // as above
	}
	return docs, err
}

// Docs lists the documentation files of acct's version id by key.
func (s *Versions) Docs(ctx context.Context, acct kernel.AccountID, id kernel.ULID) ([]port.ProviderDoc, error) {
	return s.store.Docs(ctx, acct, id) //nolint:wrapcheck // the store names the read
}

// Overview is the content of the first OVERVIEW of docs, by key, and empty
// when there is none or it cannot be read, so a version's other
// documentation shows whatever becomes of its overview.
//
// ref: Spacelift's schema, "Returns empty string if no overview doc exists or if there's an error fetching it."
func (s *Versions) Overview(ctx context.Context, docs []port.ProviderDoc) string {
	for _, d := range docs {
		if DocType(d.Type) == DocOverview {
			content, _ := s.docContent(ctx, d)
			return content
		}
	}
	return ""
}

// DocContent is the content of the documentation file of acct's version id
// whose key is key; a *Missing when the version or the file is.
//
// ref: Spacelift's schema, "Get content for a specific documentation file by key"; C137
func (s *Versions) DocContent(ctx context.Context, acct kernel.AccountID, id kernel.ULID, key string) (string, error) {
	d, err := s.store.Doc(ctx, acct, id, key)
	if errors.Is(err, port.ErrNotFound) {
		return "", &Missing{Kind: "documentation file", ID: key}
	}
	if err != nil {
		return "", err //nolint:wrapcheck // the store names the read
	}
	content, err := s.docContent(ctx, d)
	if errors.Is(err, objectstore.ErrNotFound) {
		// A replacement or a delete committed since the row was read.
		return "", &Missing{Kind: "documentation file", ID: key}
	}
	return content, err
}

func (s *Versions) docContent(ctx context.Context, d port.ProviderDoc) (string, error) {
	if s.objects == nil {
		return "", fmt.Errorf("%w: no object store holds provider version files", kernel.ErrUnavailable)
	}
	b, err := s.read(ctx, port.Upload{Key: d.Object, Size: d.Size})
	return string(b), err
}
