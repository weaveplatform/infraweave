package sourcetest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// packer writes a gzipped tar of files, or body when it is set, or fails
// with err, keeping the fetch it was asked for.
type packer struct {
	files map[string]string
	body  []byte
	err   error
	got   port.Fetch
}

func (p *packer) Archive(_ context.Context, f port.Fetch, _ []string, w io.Writer) error {
	p.got = f
	if p.err != nil {
		return p.err
	}
	if p.body != nil {
		_, err := w.Write(p.body)
		return err
	}
	zw := gzip.NewWriter(w)
	tw := tar.NewWriter(zw)
	if err := tw.WriteHeader(&tar.Header{Name: ".git/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		return err
	}
	for name, body := range p.files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			return err
		}
		if _, err := io.WriteString(tw, body); err != nil {
			return err
		}
	}
	return errors.Join(tw.Close(), zw.Close())
}

// TestUnitServerFetch checks that an archive of repo's head with its
// file, its HEAD and a configuration naming no remote passes, fetched
// from the source's URL with the credential; and that each lack, a
// remote, the credential's token in a file, a failed fetch and an
// archive that is not one are reported.
func TestUnitServerFetch(t *testing.T) {
	c := port.Credential{Username: "x-token", Token: []byte("s3cret")}
	good := map[string]string{
		repo.File: string(repo.Content), ".git/HEAD": repo.Head + "\n", ".git/config": "[core]\n",
	}
	p := &packer{files: good}
	ServerFetch(t, p, keeper{}, repo, c)
	if p.got.URL != "https://git.example/r.git" || p.got.Commit != repo.Head || p.got.Credential == nil ||
		string(p.got.Credential.Token) != "s3cret" {
		t.Errorf("fetched %+v", p.got)
	}

	for name, c := range map[string]struct {
		edit func(map[string]string)
		want string
	}{
		"no file":      {func(f map[string]string) { delete(f, repo.File) }, "the archive's " + repo.File},
		"another HEAD": {func(f map[string]string) { f[".git/HEAD"] = "abc" }, "HEAD"},
		"a remote":     {func(f map[string]string) { f[".git/config"] = "[remote \"origin\"]\n" }, "no remote"},
		"no config":    {func(f map[string]string) { delete(f, ".git/config") }, "no remote"},
		"the token":    {func(f map[string]string) { f[".git/FETCH_HEAD"] = "s3cret" }, "FETCH_HEAD holds"},
	} {
		t.Run(name, func(t *testing.T) {
			edited := maps.Clone(good)
			c.edit(edited)
			files := map[string][]byte{}
			for k, v := range edited {
				files[k] = []byte(v)
			}
			got := check(files, repo, port.Credential{Token: []byte("s3cret")})
			if !slices.ContainsFunc(got, func(p string) bool { return strings.Contains(p, c.want) }) {
				t.Errorf("problems %q, want one naming %q", got, c.want)
			}
		})
	}

	if _, err := archive(t, &packer{err: errors.New("offline")}, keeper{}, repo, c); err == nil {
		t.Error("a failed fetch passed")
	}
	if _, err := archive(t, &packer{body: []byte("not gzip")}, keeper{}, repo, c); err == nil {
		t.Error("an archive that is not one passed")
	}
	var b bytes.Buffer
	zw := gzip.NewWriter(&b)
	_, _ = zw.Write([]byte("not a tar"))
	_ = zw.Close()
	if _, err := untar(&b); err == nil {
		t.Error("a gzip that holds no tar passed")
	}
}
