package source

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/agent/wire"
)

// fetcher is a Fetcher over the default client.
func fetcher() *Fetcher { return New(http.DefaultClient) }

func ptr[T any](v T) *T { return &v }

// failingDoer fails every request with an error that names no URL.
type failingDoer struct{}

func (failingDoer) Do(*http.Request) (*http.Response, error) {
	return nil, errors.New("the store is down")
}

// TestUnitFetchRefuses checks that a source that is not an archive at an
// http or https URL with no user is refused before any request: a Git
// source among them, since the server fetches every run's commit itself.
func TestUnitFetchRefuses(t *testing.T) {
	for _, c := range []struct {
		name string
		src  wire.RunSpecSource
		err  error
		note string
	}{
		{"a file URL", wire.RunSpecSource{Kind: wire.Archive, Url: "file:///etc"}, ErrURL, ""},
		{"a URL with a user", wire.RunSpecSource{Kind: wire.Archive, Url: "https://u:p@example.com/a"}, ErrURL, ""},
		{"a Git source", wire.RunSpecSource{Kind: "git", Url: "https://example.com/r.git"}, ErrKind, `"git"`},
		{"another kind", wire.RunSpecSource{Kind: "svn", Url: "https://example.com/r"}, ErrKind, `"svn"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := fetcher()
			f.doer = failingDoer{}
			err := f.Fetch(t.Context(), filepath.Join(t.TempDir(), "ws"), wire.RunSpec{Source: c.src})
			if !errors.Is(err, c.err) || !strings.Contains(err.Error(), c.note) {
				t.Fatalf("got %v, want %v with %q", err, c.err, c.note)
			}
		})
	}
}
