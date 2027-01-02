package fs_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/fs"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/objectstoretest"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// keys derives from fixed keys 1 and 2, of which 2 is active.
type keys struct{ active uint32 }

func (k keys) DeriveKey(purpose string) ([]byte, uint32, error) {
	d, err := k.DerivedKey(purpose, k.active)
	return d, k.active, err
}

var errUnknown = errors.New("unknown key")

func (keys) DerivedKey(purpose string, id uint32) ([]byte, error) {
	if id != 1 && id != 2 {
		return nil, errUnknown
	}
	return bytes.Repeat([]byte{byte(id)}, 32), nil
}

// serve starts a bucket under a temporary root, with its routes on a
// test server whose address its signed URLs carry.
func serve(t *testing.T, k fs.Keys) (*fs.Bucket, string) {
	t.Helper()
	r := chi.NewRouter()
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	root := filepath.Join(t.TempDir(), "objects")
	b, err := fs.New(objectstore.FSConfig{Root: root, URL: srv.URL}, k)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })
	b.Routes(r)
	return b, root
}

func TestUnitFSContract(t *testing.T) {
	b, _ := serve(t, keys{active: 2})
	objectstoretest.Run(t, b, objectstoretest.Options{
		PartSize: objectstore.MinPartSize,
		Skip:     objectstoretest.Skip(objectstore.DriverFS),
	})
}

// TestUnitFSRotatedKey checks that a URL signed before a rotation still
// verifies while its key is retiring.
func TestUnitFSRotatedKey(t *testing.T) {
	r := chi.NewRouter()
	srv := httptest.NewServer(r)
	defer srv.Close()
	root := t.TempDir()
	old, err := fs.New(objectstore.FSConfig{Root: root, URL: srv.URL}, keys{active: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer old.Close()
	if _, err := old.Put(t.Context(), "s/a", strings.NewReader("x"), 1); err != nil {
		t.Fatal(err)
	}
	s, err := old.SignURL(
		t.Context(),
		http.MethodGet,
		"s/a",
		time.Minute,
		objectstore.Constraints{},
	)
	if err != nil {
		t.Fatal(err)
	}
	now, err := fs.New(objectstore.FSConfig{Root: root, URL: srv.URL}, keys{active: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer now.Close()
	now.Routes(r)
	resp, err := http.Get(s.URL) //nolint:noctx // a test request
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("a URL signed under the retiring key: %d", resp.StatusCode)
	}
}

func status(t *testing.T, method, u string, body io.Reader, length int64) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, u, body)
	if err != nil {
		t.Fatal(err)
	}
	req.ContentLength = length
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// TestUnitFSTokens checks the answers of /blobs/{token} beyond the
// contract's: which status each refusal gets.
func TestUnitFSTokens(t *testing.T) {
	b, _ := serve(t, keys{active: 2})
	ctx := t.Context()
	sign := func(method, key string, c objectstore.Constraints) string {
		s, err := b.SignURL(ctx, method, key, time.Minute, c)
		if err != nil {
			t.Fatal(err)
		}
		return s.URL
	}
	put := sign(http.MethodPut, "s/a", objectstore.Constraints{Size: 3})
	for name, tc := range map[string]struct {
		method, url string
		body        string
		length      int64
		want        int
	}{
		"larger":         {http.MethodPut, put, "abcd", 4, http.StatusRequestEntityTooLarge},
		"smaller":        {http.MethodPut, put, "ab", 2, http.StatusBadRequest},
		"no length":      {http.MethodPut, put, "abc", -1, http.StatusBadRequest},
		"not base64":     {http.MethodGet, strings.TrimSuffix(put, put[len(put)-60:]) + "!!!", "", 0, http.StatusForbidden},
		"too short":      {http.MethodGet, put[:strings.LastIndex(put, "/")+1] + "AQ", "", 0, http.StatusForbidden},
		"missing object": {http.MethodGet, sign(http.MethodGet, "s/none", objectstore.Constraints{}), "", 0, http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			var body io.Reader
			if tc.body != "" {
				body = strings.NewReader(tc.body)
			}
			if got, text := status(t, tc.method, tc.url, body, tc.length); got != tc.want {
				t.Errorf("%d %s, want %d", got, text, tc.want)
			}
		})
	}
	if _, err := b.SignURL(
		ctx,
		http.MethodDelete,
		"s/a",
		time.Minute,
		objectstore.Constraints{},
	); !errors.Is(
		err,
		objectstore.ErrMethod,
	) {
		t.Errorf("DELETE URL: %v", err)
	}
	if _, err := b.SignURL(
		ctx,
		http.MethodPut,
		"s/a",
		time.Minute,
		objectstore.Constraints{Size: 1, SHA256: []byte{1}},
	); !errors.Is(
		err,
		fs.ErrToken,
	) {
		t.Errorf("a 1-byte SHA-256: %v", err)
	}
	unknown, _ := serve(t, keys{active: 3})
	if _, err := unknown.SignURL(
		ctx,
		http.MethodGet,
		"s/a",
		time.Minute,
		objectstore.Constraints{},
	); err == nil {
		t.Error("signed without a key")
	}
}

// TestUnitFSLayout checks where objects live, that a directory is no
// object, and that no write leaves a temporary file behind.
func TestUnitFSLayout(t *testing.T) {
	b, root := serve(t, keys{active: 2})
	ctx := t.Context()
	if _, err := b.Put(ctx, "states/acct/1", strings.NewReader("abc"), 3); err != nil {
		t.Fatal(err)
	}
	if got, err := repofiles.Read(t,
		filepath.Join(root, "states", "acct", "1"),
	); err != nil ||
		string(got) != "abc" {
		t.Errorf("on disk: %q, %v", got, err)
	}
	for _, key := range []string{"states/acct", "states/acct/1/under"} {
		if _, err := b.Head(ctx, key); !errors.Is(err, objectstore.ErrNotFound) {
			t.Errorf("Head %s: %v", key, err)
		}
		if _, err := b.Get(ctx, key); !errors.Is(err, objectstore.ErrNotFound) {
			t.Errorf("Get %s: %v", key, err)
		}
	}
	if _, err := b.Put(ctx, "states/acct/2", strings.NewReader("ab"), 3); err == nil {
		t.Error("short write")
	}
	if left, _ := os.ReadDir(filepath.Join(root, ".tmp")); len(left) != 0 {
		t.Errorf("temporary files left: %d", len(left))
	}
	if _, err := b.Put(ctx, "../escape", strings.NewReader("x"), 1); err == nil {
		t.Error("a key outside the root was written")
	}
	if err := b.Delete(ctx, "states/acct"); err != nil {
		t.Errorf("deleting a directory's name: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "states", "acct", "1")); err != nil {
		t.Errorf("deleting a directory's name removed its objects: %v", err)
	}
	if _, err := b.Put(ctx, "states/acct/1/under", strings.NewReader("x"), 1); err == nil {
		t.Error("a key under an object was written")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := b.Put(
		cancelled,
		"states/acct/3",
		strings.NewReader("abc"),
		3,
	); !errors.Is(
		err,
		context.Canceled,
	) {
		t.Errorf("a cancelled write: %v", err)
	}
	blocked := t.TempDir()
	if err := os.WriteFile(filepath.Join(blocked, ".tmp"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.New(objectstore.FSConfig{Root: blocked}, keys{}); err == nil {
		t.Error("a root whose .tmp is a file opened")
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := fs.New(
		objectstore.FSConfig{Root: filepath.Join(file, "sub")},
		keys{},
	); err == nil {
		t.Error("a root under a file opened")
	}
}

// TestUnitFSMovingTransfers checks, on a listener whose read and write
// timeouts are far shorter than the transfers, that an upload paused past
// them and a download read slowly past them both complete while they keep
// moving, and that an upload that stops moving loses its connection once
// it stalls and stores nothing.
func TestUnitFSMovingTransfers(t *testing.T) {
	const timeout = 300 * time.Millisecond
	ctx := t.Context()
	// serve serves a bucket on a listener with the read and write timeouts
	// timeout, zero for none. It sends on started as each PUT's handler
	// starts, by when the listener has set the request's read deadline,
	// and on finished once the handler has returned.
	serve := func(timeout time.Duration) (b *fs.Bucket, started, finished <-chan struct{}) {
		r := chi.NewRouter()
		start, finish := make(chan struct{}, 1), make(chan struct{}, 1)
		signal := func(c chan struct{}) {
			select {
			case c <- struct{}{}:
			default:
			}
		}
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				if req.Method != http.MethodPut {
					next.ServeHTTP(w, req)
					return
				}
				signal(start)
				defer signal(finish)
				next.ServeHTTP(w, req)
			})
		})
		srv := httptest.NewUnstartedServer(r)
		srv.Config.ReadTimeout, srv.Config.WriteTimeout = timeout, timeout
		srv.Start()
		t.Cleanup(srv.Close)
		b, err := fs.New(objectstore.FSConfig{
			Root: filepath.Join(t.TempDir(), "objects"), URL: srv.URL,
		}, keys{active: 2})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = b.Close() })
		b.Routes(r)
		return b, start, finish
	}
	sign := func(b *fs.Bucket, method, key string, size int64) string {
		s, err := b.SignURL(ctx, method, key, time.Minute, objectstore.Constraints{Size: size})
		if err != nil {
			t.Fatal(err)
		}
		return s.URL
	}
	// upload PUTs size bytes to key, which send writes to its body.
	upload := func(b *fs.Bucket, key string, size int, send func(*io.PipeWriter)) (int, error) {
		pr, pw := io.Pipe()
		go send(pw)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPut, sign(b, http.MethodPut, key,
			int64(size)), pr)
		req.ContentLength = int64(size)
		resp, err := http.DefaultClient.Do(req)
		_ = pr.Close()
		if err != nil {
			return 0, err
		}
		_ = resp.Body.Close()
		return resp.StatusCode, nil
	}
	chunk := bytes.Repeat([]byte("x"), 1<<10)

	// Each pause outlasts the listener's read deadline, and the transfer's
	// stall is moving.Stall, so a client that runs late only lengthens
	// pauses the upload survives anyway.
	b, started, _ := serve(timeout)
	code, err := upload(b, "s/paused", 3*len(chunk), func(pw *io.PipeWriter) {
		select {
		case <-started:
		case <-ctx.Done():
			return
		}
		for i := range 3 {
			if i > 0 {
				<-time.After(2 * timeout)
			}
			if _, err := pw.Write(chunk); err != nil {
				return
			}
		}
		_ = pw.Close()
	})
	if err != nil || code != http.StatusOK {
		t.Errorf("a paused upload = %d, %v", code, err)
	}

	// The listener has no timeouts, so only the stall ends an upload whose
	// rest never comes. The client holds the rest back until the handler
	// has returned, since net/http's client answers only once the body it
	// is sending ends.
	stalled, _, finished := serve(0)
	fs.SetStall(stalled, 100*time.Millisecond)
	code, err = upload(stalled, "s/stalled", 2*len(chunk), func(pw *io.PipeWriter) {
		if _, err := pw.Write(chunk); err != nil {
			return
		}
		select {
		case <-finished:
		case <-ctx.Done():
		}
		_ = pw.CloseWithError(io.ErrUnexpectedEOF)
	})
	if err == nil && code == http.StatusOK {
		t.Error("a stalled upload completed")
	}
	if _, err := stalled.Head(ctx, "s/stalled"); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("a stalled upload stored: %v", err)
	}

	// Reading 64 KiB every 5ms keeps the download moving for longer than
	// the listener's write deadline.
	const size = 16 << 20
	if _, err := b.Put(ctx, "s/large", bytes.NewReader(make([]byte, size)), size); err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, sign(b, http.MethodGet, "s/large", 0),
		nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, buf := 0, make([]byte, 64<<10)
	for {
		n, err := io.ReadFull(resp.Body, buf)
		got += n
		if err != nil {
			break
		}
		<-time.After(5 * time.Millisecond)
	}
	if got != size {
		t.Errorf("a slow download read %d of %d bytes", got, size)
	}
}

// TestUnitSignedGetKeepsTheKeysName checks that a signed GET URL's path
// ends in the last segment of its object's key, so a client that picks
// an unpacker from the path's extension, as go-getter does for a
// module's .tar.gz, reads it as the key names it, and that the URL serves
// the object.
//
// ref: decision 0014 § "Module protocol"
func TestUnitSignedGetKeepsTheKeysName(t *testing.T) {
	b, _ := serve(t, keys{active: 2})
	body := []byte("archive")
	if _, err := b.Put(t.Context(), "a/b/c.tar.gz", bytes.NewReader(body), int64(len(body))); err != nil {
		t.Fatal(err)
	}
	s, err := b.SignURL(t.Context(), http.MethodGet, "a/b/c.tar.gz", time.Minute, objectstore.Constraints{})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(s.URL)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(u.Path, "/c.tar.gz") {
		t.Fatalf("the signed GET URL's path is %s, want one ending /c.tar.gz", u.Path)
	}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, s.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || !bytes.Equal(got, body) {
		t.Fatalf("the signed GET URL answered %d %q, want 200 %q", resp.StatusCode, got, body)
	}
}
