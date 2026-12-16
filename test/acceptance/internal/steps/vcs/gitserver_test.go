package vcs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/storer"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/server"
	"github.com/go-git/go-git/v5/storage/memory"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// gitRequest is one request the Git stand-in received: its URL and its
// Authorization header.
type gitRequest struct {
	URL, Authorization string
}

// gitStandIn is a GitHub origin serving Git's smart HTTP protocol for one
// in-memory repository, recording every request it receives.
type gitStandIn struct {
	*httptest.Server
	storage *memory.Storage

	mu       sync.Mutex
	requests []gitRequest
}

func (g *gitStandIn) Load(*transport.Endpoint) (storer.Storer, error) { return g.storage, nil }

func (g *gitStandIn) received() []gitRequest {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]gitRequest(nil), g.requests...)
}

// newGitStandIn serves owner/repository.git at the returned server's URL.
func newGitStandIn(t *testing.T, owner, repository string) *gitStandIn {
	t.Helper()
	g := &gitStandIn{storage: memory.NewStorage()}
	git := server.NewServer(g)
	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			g.mu.Lock()
			g.requests = append(g.requests, gitRequest{URL: req.URL.String(), Authorization: req.Header.Get("Authorization")})
			g.mu.Unlock()
			next.ServeHTTP(w, req)
		})
	})
	r.Route("/"+owner+"/"+repository+".git", func(r chi.Router) {
		r.Get("/info/refs", func(w http.ResponseWriter, req *http.Request) {
			service := req.URL.Query().Get("service")
			var ar *packp.AdvRefs
			var err error
			switch service {
			case transport.UploadPackServiceName:
				var s transport.UploadPackSession
				if s, err = git.NewUploadPackSession(nil, nil); err == nil {
					ar, err = s.AdvertisedReferencesContext(req.Context())
				}
			case transport.ReceivePackServiceName:
				var s transport.ReceivePackSession
				if s, err = git.NewReceivePackSession(nil, nil); err == nil {
					ar, err = s.AdvertisedReferencesContext(req.Context())
				}
			default:
				http.Error(w, "dumb HTTP is not served", http.StatusForbidden)
				return
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			ar.Prefix = [][]byte{[]byte("# service=" + service), pktline.Flush}
			w.Header().Set("Content-Type", "application/x-"+service+"-advertisement")
			_ = ar.Encode(w)
		})
		r.Post("/"+transport.UploadPackServiceName, func(w http.ResponseWriter, req *http.Request) {
			up, err := decodeUploadPack(req.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			s, err := git.NewUploadPackSession(nil, nil)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			resp, err := s.UploadPack(req.Context(), up)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/x-git-upload-pack-result")
			_ = resp.Encode(w)
		})
		r.Post("/"+transport.ReceivePackServiceName, func(w http.ResponseWriter, req *http.Request) {
			update := packp.NewReferenceUpdateRequest()
			if err := update.Decode(req.Body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			// A push that only deletes sends no packfile, as Git's protocol
			// says; the decoder hands the empty rest of the body on as one.
			if !slices.ContainsFunc(update.Commands, func(c *packp.Command) bool { return c.Action() != packp.Delete }) {
				update.Packfile = nil
			}
			s, err := git.NewReceivePackSession(nil, nil)
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			status, err := s.ReceivePack(req.Context(), update)
			w.Header().Set("Content-Type", "application/x-git-receive-pack-result")
			if status != nil {
				_ = status.Encode(w)
				return
			}
			if err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
			}
		})
	})
	g.Server = httptest.NewServer(r)
	t.Cleanup(g.Close)
	return g
}

// decodeUploadPack reads a stateless upload-pack request: its wants, up
// to a flush, then its haves, up to done.
func decodeUploadPack(body io.Reader) (*packp.UploadPackRequest, error) {
	raw, err := io.ReadAll(body)
	if err != nil {
		return nil, err //nolint:wrapcheck // the stand-in's own read
	}
	up := packp.NewUploadPackRequest()
	r := bytes.NewReader(raw)
	if err := up.Decode(r); err != nil {
		return nil, err //nolint:wrapcheck // the stand-in's own decode
	}
	s := pktline.NewScanner(r)
	for s.Scan() {
		line := strings.TrimSpace(string(s.Bytes()))
		if line == "done" {
			return up, nil
		}
		if have, ok := strings.CutPrefix(line, "have "); ok {
			up.Haves = append(up.Haves, plumbing.NewHash(have))
		}
	}
	if err := s.Err(); err != nil {
		return nil, err //nolint:wrapcheck // the stand-in's own scan
	}
	return up, nil
}

// branch is the stand-in's branch name, and whether it exists.
func (g *gitStandIn) branch(t *testing.T, name string) (plumbing.Hash, bool) {
	t.Helper()
	ref, err := g.storage.Reference(plumbing.NewBranchReferenceName(name))
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return plumbing.ZeroHash, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return ref.Hash(), true
}

// apiStandIn is a deployment's API as the GitHub sources reach it,
// recording each request's method, path and body.
type apiStandIn struct {
	mu       sync.Mutex
	requests []string
	bodies   []any
}

func (a *apiStandIn) do(_ context.Context, method, path string, body any) (harness.Response, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.requests = append(a.requests, method+" "+path)
	a.bodies = append(a.bodies, body)
	switch {
	case method == http.MethodPost && path == "/api/v1/github-enterprise-integrations":
		return harness.Response{Status: http.StatusCreated, Body: []byte(`{"id":"01JINTEGRATION0000000000000"}`)}, nil
	case method == http.MethodDelete:
		return harness.Response{Status: http.StatusOK, Body: []byte(`{}`)}, nil
	}
	return harness.Response{Status: http.StatusNotFound}, nil
}
