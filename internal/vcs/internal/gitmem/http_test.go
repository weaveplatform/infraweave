package gitmem

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp/capability"
)

// TestUnitServeUploadPackMultiACK checks that a whole-history fetch that
// asks for multi_ack with no haves, as a client of Azure DevOps sends
// one, is answered with a pack rather than refused.
func TestUnitServeUploadPackMultiACK(t *testing.T) {
	r := New()
	head := r.Commit("main", "first", map[string]string{"main.tf": "x"})
	srv := httptest.NewServer(http.HandlerFunc(r.ServeUploadPack))
	t.Cleanup(srv.Close)

	req := packp.NewUploadPackRequest()
	req.Wants = []plumbing.Hash{plumbing.NewHash(head)}
	must(req.Capabilities.Set(capability.MultiACK))
	must(req.Capabilities.Set(capability.OFSDelta))
	var body bytes.Buffer
	must(req.UploadRequest.Encode(&body))
	must(req.UploadHaves.Encode(&body, true))
	post, err := http.NewRequestWithContext(t.Context(), http.MethodPost, srv.URL+"/repo.git/git-upload-pack", &body)
	if err != nil {
		t.Fatal(err)
	}
	post.Header.Set("Content-Type", "application/x-git-upload-pack-request")
	resp, err := srv.Client().Do(post)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil || !bytes.Contains(got, []byte("PACK")) {
		t.Errorf("the upload answered %q, %v; want a pack", got, err)
	}
}
