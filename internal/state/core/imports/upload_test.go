package imports

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/state/statetest"
)

// TestUnitUpload checks that an upload is stored under its object and
// subject in the uploads store, live once whole, that a second one
// answers ErrUploaded, and that another subject's lands elsewhere.
func TestUnitUpload(t *testing.T) {
	acct, object := kernel.NewAccountID(), kernel.NewULID()
	b := statetest.NewObjects()
	s := New(Deps{DB: statetest.DB{}, Store: statetest.NewStore(), Objects: b})
	body := []byte(`{"version": 4}`)
	if err := s.Upload(t.Context(), acct, object, "user:a", bytes.NewReader(body),
		int64(len(body))); err != nil {
		t.Fatal(err)
	}
	k := string(objectstore.Uploads) + "/" + UploadKey(acct, object, "user:a")
	if b.States[k] != "live" || !bytes.Equal(b.Contents[k], body) {
		t.Errorf("the upload is %q under %s", b.States[k], k)
	}
	if !strings.HasPrefix(UploadKey(acct, object, "user:a"), acct.String()+"/state/"+
		object.String()+"/") || UploadKey(acct, object, "user:b") == UploadKey(acct, object, "user:a") {
		t.Error("an upload's key does not name its account, object and subject")
	}
	err := s.Upload(t.Context(), acct, object, "user:a", bytes.NewReader(body), int64(len(body)))
	if !errors.Is(err, ErrUploaded) {
		t.Errorf("a second upload = %v", err)
	}
	if err := s.Upload(t.Context(), acct, object, "user:b", bytes.NewReader(body),
		int64(len(body))); err != nil {
		t.Errorf("another subject's upload = %v", err)
	}
	b.FailOn = "Put"
	if err := s.Upload(t.Context(), acct, kernel.NewULID(), "user:a", bytes.NewReader(body),
		int64(len(body))); !errors.Is(err, statetest.ErrDown) {
		t.Errorf("a failing store = %v", err)
	}
	b.FailOn = "Commit"
	if err := s.Upload(t.Context(), acct, kernel.NewULID(), "user:a", bytes.NewReader(body),
		int64(len(body))); !errors.Is(err, statetest.ErrDown) {
		t.Errorf("a failing commit = %v", err)
	}
}
