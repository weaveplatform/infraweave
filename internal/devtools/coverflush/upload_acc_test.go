package coverflush

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/objectstore/objectstoretest"
)

// TestAccUploadWritesToAnObjectStore uploads through the s3 driver to
// RustFS, the S3-compatible store test/deps pins, and reads every object
// back from the store.
func TestAccUploadWritesToAnObjectStore(t *testing.T) {
	b := objectstoretest.S3(t, "coverage")
	dir := t.TempDir()
	for name, content := range map[string]string{meta: "meta bytes", counters: "counter bytes"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	term := make(chan struct{})
	close(term)
	if err := Upload(t.Context(), term, UploadSettings{Dir: dir, Prefix: "coverage", Wait: time.Second}, b, "ip-10-0-1-17", io.Discard); err != nil {
		t.Fatal(err)
	}
	for name, content := range map[string]string{meta: "meta bytes", counters: "counter bytes"} {
		r, err := b.Get(t.Context(), "coverage/ip-10-0-1-17/"+name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		raw, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil || string(raw) != content {
			t.Errorf("%s reads back %q, %v", name, raw, err)
		}
	}
}
