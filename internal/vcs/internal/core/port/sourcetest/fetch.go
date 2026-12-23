package sourcetest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// ServerFetch fails t unless the server's fetch of r's Head through a,
// with c as the integration's credential, packs a run's source archive
// of it, the way a run's handover builds one: r's File with its Content,
// a .git whose HEAD is Head and whose configuration names no remote, and
// no byte of c's token anywhere in it, so the run that downloads it holds
// no credential.
//
// ref: decision 0012 § "Source access for runs"
func ServerFetch(t *testing.T, a port.Archiver, src port.Source, r Repository, c port.Credential) {
	t.Helper()
	files, err := archive(t, a, src, r, c)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range check(files, r, c) {
		t.Error(p)
	}
}

// archive is the regular files of the archive a packs of r's Head.
func archive(t *testing.T, a port.Archiver, src port.Source, r Repository, c port.Credential) (map[string][]byte, error) {
	var b bytes.Buffer
	f := port.Fetch{URL: src.SourceURL(r.Repo, r.Head), Commit: r.Head, Credential: &c, Limit: 64 << 20}
	if wh, ok := src.(port.WholeHistory); ok {
		f.WholeHistory = wh.WholeHistory()
	}
	if err := a.Archive(t.Context(), f, nil, &b); err != nil {
		return nil, fmt.Errorf("sourcetest: the server's fetch of %s: %w", r.Head, err)
	}
	return untar(&b)
}

// check lists what files, an archive's, lacks or holds against r and c.
func check(files map[string][]byte, r Repository, c port.Credential) []string {
	var problems []string
	if got := files[r.File]; !bytes.Equal(got, r.Content) {
		problems = append(problems, fmt.Sprintf("the archive's %s = %q, want %q", r.File, got, r.Content))
	}
	if head := strings.TrimSpace(string(files[".git/HEAD"])); head != r.Head {
		problems = append(problems, fmt.Sprintf("the archive's HEAD = %q, want %s", head, r.Head))
	}
	if cfg := files[".git/config"]; cfg == nil || bytes.Contains(cfg, []byte("[remote")) {
		problems = append(problems, fmt.Sprintf("the archive's .git/config is %q, want one naming no remote", cfg))
	}
	for name, body := range files {
		if len(c.Token) > 0 && bytes.Contains(body, c.Token) {
			problems = append(problems, "the archive's "+name+" holds the credential's token")
		}
	}
	return problems
}

// untar reads the gzipped tar r holds, its regular files' contents by
// name.
func untar(r io.Reader) (map[string][]byte, error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("sourcetest: %w", err)
	}
	tr := tar.NewReader(zr)
	out := map[string][]byte{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("sourcetest: %w", err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			return nil, fmt.Errorf("sourcetest: %w", err)
		}
		out[h.Name] = body
	}
}
