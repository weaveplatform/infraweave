package registry

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// providerDocsSteps pack a provider version's documentation as a
// publishing client does, one base64-encoded gzipped tarball kept as
// {name}, and read what the version answers of it.
type providerDocsSteps struct {
	w *harness.World
	// archives are the entries of each archive packed, by name.
	archives map[string][]docEntry
}

// docEntry is one entry of a documentation archive: a regular file of
// content, or a symbolic link to link when that is set.
type docEntry struct {
	path    string
	content []byte
	link    string
}

func (s *providerDocsSteps) register(sc *godog.ScenarioContext) {
	sc.Before(func(ctx context.Context, _ *godog.Scenario) (context.Context, error) {
		s.archives = map[string][]docEntry{}
		return ctx, nil
	})
	sc.Step(`^the documentation archive "(\w+)" holds(?: in its directory "([^"]+)")? the files:$`, s.files)
	sc.Step(`^the documentation archive "(\w+)" holds (\d+) files? of (\d+) bytes(?: named "([^"]+)")?$`, s.sized)
	sc.Step(`^the documentation archive "(\w+)" holds the symbolic link "([^"]+)" to "([^"]+)"$`, s.symlink)
	sc.Step(`^the documentation archive "(\w+)" holds "([^"]+)", which is not UTF-8$`, s.notUTF8)
	sc.Step(`^the documentation archive "(\w+)" is (\d+) bytes that are no archive$`, s.noArchive)
	sc.Step(`^the answer's docs lists(?: in the directory "([^"]+)")? the files:$`, s.lists)
	sc.Step(`^the answer's docs lists (\d+) files$`, s.counts)
	sc.Step(`^the answer is the documentation file "([^"]+)"(?: in the directory "([^"]+)")? of the archive "(\w+)"$`, s.isFile)
}

// files packs table's rows of path below dir and content, each \n a newline.
func (s *providerDocsSteps) files(name, dir string, table *godog.Table) error {
	entries := make([]docEntry, 0, len(table.Rows))
	for i, row := range table.Rows {
		if len(row.Cells) != 2 {
			return fmt.Errorf("%w: row %d: want path and content", harness.ErrStep, i+1)
		}
		content := strings.ReplaceAll(row.Cells[1].Value, `\n`, "\n")
		entries = append(entries, docEntry{path: path.Join(dir, row.Cells[0].Value), content: []byte(content)})
	}
	return s.pack(name, entries)
}

// printable is n bytes of ASCII letters and digits that a compressor
// cannot shorten to nothing, the same for the same seed.
func printable(n, seed int) []byte {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	out := make([]byte, n)
	x := uint64(seed)*0x9E3779B97F4A7C15 + 1 //nolint:gosec // a scenario's small count
	for i := range out {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		out[i] = alphabet[x>>58]
	}
	return out
}

// sized packs count files of size bytes, named path when the step names
// one and docs/guides/<number>.md otherwise.
func (s *providerDocsSteps) sized(name, count, size, path string) error {
	n, _ := strconv.Atoi(count)
	bytes, _ := strconv.Atoi(size)
	entries := make([]docEntry, 0, n)
	for i := range n {
		p := path
		if p == "" {
			p = fmt.Sprintf("docs/guides/%04d.md", i+1)
		}
		entries = append(entries, docEntry{path: p, content: printable(bytes, i+1)})
	}
	return s.pack(name, entries)
}

func (s *providerDocsSteps) symlink(name, path, target string) error {
	return s.pack(name, []docEntry{{path: path, link: target}})
}

func (s *providerDocsSteps) notUTF8(name, path string) error {
	return s.pack(name, []docEntry{{path: path, content: []byte("caf\xe9\n")}})
}

func (s *providerDocsSteps) noArchive(name, size string) error {
	n, _ := strconv.Atoi(size)
	s.w.IDs[name] = base64.StdEncoding.EncodeToString(printable(n, 1))
	return nil
}

// pack keeps entries as the archive name, base64-encoded as {name}.
func (s *providerDocsSteps) pack(name string, entries []docEntry) error {
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		h := &tar.Header{Typeflag: tar.TypeReg, Name: e.path, Mode: 0o644, Size: int64(len(e.content))}
		if e.link != "" {
			h = &tar.Header{Typeflag: tar.TypeSymlink, Name: e.path, Linkname: e.link, Mode: 0o777}
		}
		if err := tw.WriteHeader(h); err != nil {
			return fmt.Errorf("%w: %w", harness.ErrStep, err)
		}
		if _, err := tw.Write(e.content); err != nil {
			return fmt.Errorf("%w: %w", harness.ErrStep, err)
		}
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	if err := zw.Close(); err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	s.archives[name] = entries
	s.w.IDs[name] = base64.StdEncoding.EncodeToString(b.Bytes())
	return nil
}

// docFile is a documentation file as a version lists it.
type docFile struct {
	Key      string `json:"key"`
	Filename string `json:"filename"`
	Type     string `json:"type"`
}

// listed are the documentation files of the last answer, a version.
func (s *providerDocsSteps) listed() ([]docFile, error) {
	var v struct {
		Docs *struct {
			Files []docFile `json:"files"`
		} `json:"docs"`
	}
	r := s.w.Last()
	if json.Unmarshal(r.Body, &v) != nil || v.Docs == nil {
		return nil, fmt.Errorf("%w: no docs in %d %s", harness.ErrStep, r.Status, r.Body)
	}
	return v.Docs.Files, nil
}

// lists checks the last answer's files against table's rows of key below
// dir, filename and type, in order.
func (s *providerDocsSteps) lists(dir string, table *godog.Table) error {
	got, err := s.listed()
	if err != nil {
		return err
	}
	want := make([]docFile, 0, len(table.Rows))
	for i, row := range table.Rows {
		if len(row.Cells) != 3 {
			return fmt.Errorf("%w: row %d: want key, filename and type", harness.ErrStep, i+1)
		}
		want = append(want, docFile{Key: path.Join(dir, row.Cells[0].Value), Filename: row.Cells[1].Value, Type: row.Cells[2].Value})
	}
	if !slices.Equal(got, want) {
		return fmt.Errorf("%w: the version lists the documentation %+v, want %+v", harness.ErrStep, got, want)
	}
	return nil
}

func (s *providerDocsSteps) counts(want string) error {
	got, err := s.listed()
	if err != nil {
		return err
	}
	if n, _ := strconv.Atoi(want); len(got) != n {
		return fmt.Errorf("%w: the version lists %d documentation files, want %s", harness.ErrStep, len(got), want)
	}
	return nil
}

// isFile checks that the last answer is 200 with a JSON string of the
// bytes path was packed with.
func (s *providerDocsSteps) isFile(name, dir, archive string) error {
	name = path.Join(dir, name)
	var got string
	r := s.w.Last()
	if r.Status != 200 || json.Unmarshal(r.Body, &got) != nil {
		return fmt.Errorf("%w: no text in %d %s", harness.ErrStep, r.Status, r.Body)
	}
	i := slices.IndexFunc(s.archives[archive], func(e docEntry) bool { return e.path == name })
	if i < 0 {
		return fmt.Errorf("%w: the archive %q holds no %q", harness.ErrStep, archive, name)
	}
	if want := string(s.archives[archive][i].content); got != want {
		return fmt.Errorf("%w: %s reads %q, want %q", harness.ErrStep, name, got, want)
	}
	return nil
}
