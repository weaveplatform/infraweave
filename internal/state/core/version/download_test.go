package version

import (
	"errors"
	"io"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	stateapi "github.com/weaveplatform/infraweave/internal/state/api"
	"github.com/weaveplatform/infraweave/internal/state/core/model"
	"github.com/weaveplatform/infraweave/internal/state/statetest"
)

// TestUnitDownload checks that a download opens its version of its
// stack, and answers ErrGone for a version that is gone, another stack's,
// or one whose object is.
func TestUnitDownload(t *testing.T) {
	acct, stack := kernel.NewAccountID(), kernel.NewULID()
	m, b := statetest.NewStore(), statetest.NewObjects()
	s := New(Deps{DB: statetest.DB{}, Store: m, Objects: b})
	v := model.Version{Version: stateapi.Version{ID: kernel.NewULID(), Stack: stack}, Key: "k"}
	if err := m.AddVersion(t.Context(), acct, v); err != nil {
		t.Fatal(err)
	}
	b.Contents["states/k"], b.States["states/k"] = []byte("state"), "live"
	got, r, err := s.Download(t.Context(), acct, stack, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(r)
	r.Close()
	if got.ID != v.ID || string(data) != "state" {
		t.Errorf("Download = %+v, %q", got, data)
	}
	for name, c := range map[string]struct{ stack, version kernel.ULID }{
		"an unknown version": {stack, kernel.NewULID()},
		"another stack's":    {kernel.NewULID(), v.ID},
	} {
		if _, _, err := s.Download(t.Context(), acct, c.stack, c.version); !errors.Is(err, ErrGone) {
			t.Errorf("%s = %v", name, err)
		}
	}
	b.States["states/k"] = "deleting"
	if _, _, err := s.Download(t.Context(), acct, stack, v.ID); !errors.Is(err, ErrGone) {
		t.Errorf("a deleted object = %v", err)
	}
	b.FailOn = "Open"
	if _, _, err := s.Download(t.Context(), acct, stack, v.ID); !errors.Is(err, statetest.ErrDown) {
		t.Errorf("a failing object store = %v", err)
	}
	m.FailMethod = "Version"
	if _, _, err := s.Download(t.Context(), acct, stack, v.ID); !errors.Is(err, statetest.ErrDown) {
		t.Errorf("a failing store = %v", err)
	}
}
