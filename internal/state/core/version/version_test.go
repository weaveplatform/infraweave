package version

import (
	"bytes"
	"context"
	"crypto/fips140"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
	stateapi "github.com/weaveplatform/infraweave/internal/state/api"
	"github.com/weaveplatform/infraweave/internal/state/core/lock"
	"github.com/weaveplatform/infraweave/internal/state/core/model"
	"github.com/weaveplatform/infraweave/internal/state/core/port"
	"github.com/weaveplatform/infraweave/internal/state/statetest"
)

// writes is a service over a fresh store and bucket, with the workspace
// of target existing and run holding its exclusive lock x.
type writes struct {
	m      *statetest.Store
	b      *statetest.Objects
	s      *Service
	target model.Target
	run    kernel.ULID
}

func newWrites() writes {
	m, b := statetest.NewStore(), statetest.NewObjects()
	w := writes{
		m: m, b: b, s: New(Deps{DB: statetest.DB{}, Store: m, Stacks: m, Objects: b}),
		target: model.Target{Account: kernel.NewAccountID(), Stack: kernel.NewULID(), Workspace: "blue"},
		run:    kernel.NewULID(),
	}
	m.Workspaces[w.target] = true
	m.Held[w.target] = []model.Lock{statetest.LockOf("x", model.Exclusive, w.run)}
	return w
}

// write writes body under lock x, with md5 as its Content-MD5.
func (w writes) write(t *testing.T, body, md5 string) (bool, error) {
	t.Helper()
	return w.s.Write(t.Context(), Write{
		Target: w.target, Run: w.run, LockID: "x", Body: strings.NewReader(body),
		Size: int64(len(body)), ContentMD5: md5,
	})
}

// plain is a plain state of serial 1, and plainMD5 its Content-MD5,
// given as text so the test runs no MD5 under fips140=only.
const (
	plain    = `{"version":4,"serial":1,"lineage":"l"}`
	plainMD5 = "VXaZ0ITmi5uNhBzmzahNVw=="
)

// TestUnitStateWrite checks that a write under the run's exclusive lock
// adds a version whose object is live and whose metadata the body gives,
// a plain or client-encrypted state's optional serial and lineage,
// under a key of the account, the stack, the workspace's SHA-256 and the
// version; that the same body again adds none and deletes its object;
// and that a body that is no state, or fails its Content-MD5 outside
// fips140=only, has its object deleted and adds none.
func TestUnitStateWrite(t *testing.T) {
	w := newWrites()
	added, err := w.write(t, plain, plainMD5)
	if err != nil || !added {
		t.Fatalf("a plain state: %v, %v", added, err)
	}
	v := w.m.CurrentVersions[w.target]
	sum := sha256.Sum256([]byte(plain))
	wantKey := fmt.Sprintf("%s/%s/%x/%s", w.target.Account, w.target.Stack,
		sha256.Sum256([]byte("blue")), v.ID)
	if v.Key != wantKey || v.Stack != w.target.Stack || v.Workspace != "blue" ||
		v.Size != int64(len(plain)) || !bytes.Equal(v.SHA256, sum[:]) || v.Serial == nil ||
		*v.Serial != 1 || v.Lineage == nil || *v.Lineage != "l" || v.ClientEncrypted ||
		v.Run == nil || *v.Run != w.run {
		t.Errorf("version %+v, key %s, want %s", v, v.Key, wantKey)
	}
	if got := w.b.ByState(); !reflect.DeepEqual(got, map[string][]string{
		"live": {"states/" + wantKey},
	}) {
		t.Errorf("objects %v", got)
	}

	if added, err := w.write(t, plain, ""); err != nil || added {
		t.Errorf("the same body again: %v, %v", added, err)
	}
	if w.m.CurrentVersions[w.target].ID != v.ID || len(w.b.ByState()["deleting"]) != 1 {
		t.Errorf("the same body again made %+v current, objects %v", w.m.CurrentVersions[w.target],
			w.b.ByState())
	}

	encrypted := statetest.RecordedEncryptedState(t)
	if added, err := w.write(t, encrypted, ""); err != nil || !added {
		t.Fatalf("a client-encrypted state: %v, %v", added, err)
	}
	if e := w.m.CurrentVersions[w.target]; !e.ClientEncrypted || e.Serial == nil || *e.Serial != 1 ||
		e.Lineage == nil || *e.Lineage != "e281addb-85f8-03d1-e5b8-f797b7fc1b6e" {
		t.Errorf("a client-encrypted version %+v", e)
	}
	if added, err := w.write(t, statetest.EncryptedState, ""); err != nil || !added {
		t.Fatalf("an envelope without metadata: %v, %v", added, err)
	}
	if e := w.m.CurrentVersions[w.target]; !e.ClientEncrypted || e.Serial != nil || e.Lineage != nil {
		t.Errorf("an envelope without metadata %+v", e)
	}

	// A state larger than the decoder's and the pipe's buffers streams
	// past the scan.
	big := `{"version":4,"serial":2,"lineage":"l","resources":[` +
		strings.Repeat(`{"a":[1,2.5,{"b":null,"c":"`+strings.Repeat("x", 100)+`"}]},`, 10000) +
		`true]}`
	if added, err := w.write(t, big, ""); err != nil || !added ||
		*w.m.CurrentVersions[w.target].Serial != 2 {
		t.Errorf("a large state: %v, %v", added, err)
	}

	for _, body := range []string{
		``, `{}`, `{"meta":{}}`, `{"encrypted_data":"eA=="}`, `{"encryption_version":"v0"}`,
		`{"encrypted_data":"eA==","encryption_version":"v0","serial":"1"}`,
		`{"encrypted_data":"eA==","encryption_version":"v0","lineage":2}`,
		`[]`, `"s"`, `{"version":4,"serial":1}`, `{"version":4,"lineage":"l"}`,
		`{"serial":1,"lineage":"l"}`, `{"version":4,"serial":"1","lineage":"l"}`,
		`{"version":4,"serial":1.5,"lineage":"l"}`, `{"version":4,"serial":-1,"lineage":"l"}`,
		`{"version":4,"serial":1,"lineage":2}`, `{"version":4,"serial":1,"lineage":"l"} {}`,
		`{"version":4,"serial":1,"lineage":"l"`, `{"version":[4,`, `{"a":1,}`, `{"serial":}`,
		`{"lineage":}`,
	} {
		deleting := len(w.b.ByState()["deleting"])
		current := w.m.CurrentVersions[w.target].ID
		if added, err := w.write(t, body, ""); !errors.Is(err, ErrState) || added {
			t.Errorf("%q: %v, %v", body, added, err)
		}
		if len(w.b.ByState()["deleting"]) != deleting+1 || w.m.CurrentVersions[w.target].ID != current {
			t.Errorf("%q left objects %v", body, w.b.ByState())
		}
	}

	for i, md5 := range []string{"AAAAAAAAAAAAAAAAAAAAAA==", "not base64"} {
		added, err := w.write(t, fmt.Sprintf(`{"version":4,"serial":%d,"lineage":"l"}`, 7+i), md5)
		if fips140.Enforced() {
			if err != nil || !added {
				t.Errorf("Content-MD5 %q under fips140=only: %v, %v", md5, added, err)
			}
			continue
		}
		if !errors.Is(err, ErrMD5) || added {
			t.Errorf("Content-MD5 %q: %v, %v", md5, added, err)
		}
	}
}

// TestUnitStateEnvelopeMetadata keeps each optional metadata field and
// ignores a plain format version on an envelope, preserving its bytes.
func TestUnitStateEnvelopeMetadata(t *testing.T) {
	for _, tt := range []struct {
		name, fields string
		serial       *int64
		lineage      *string
	}{
		{name: "neither"},
		{name: "serial only", fields: `,"serial":2`, serial: new(int64(2))},
		{name: "lineage only", fields: `,"lineage":"l"`, lineage: new("l")},
		{name: "plain version ignored", fields: `,"version":{"ignored":[4]},"serial":2,"lineage":"l"`, serial: new(int64(2)), lineage: new("l")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := newWrites()
			body := `{"encrypted_data":"eA==","encryption_version":"v0"` + tt.fields + `}`
			if added, err := w.write(t, body, ""); err != nil || !added {
				t.Fatalf("write = %v, %v", added, err)
			}
			v, r, ok, err := w.s.Read(t.Context(), w.target)
			if err != nil || !ok {
				t.Fatalf("read = %v, %v", ok, err)
			}
			defer r.Close()
			got, err := io.ReadAll(r)
			if err != nil || string(got) != body || !v.ClientEncrypted ||
				!reflect.DeepEqual(v.Serial, tt.serial) || !reflect.DeepEqual(v.Lineage, tt.lineage) {
				t.Errorf("read = %+v, %q, %v", v, got, err)
			}
		})
	}
}

// TestUnitStateWriteLock checks that a write without the run's exclusive
// lock of its ID is refused before its body streams, naming the holder,
// or {} when no lock is held; and that one whose lock goes while its body
// streams is refused as it commits, its object deleted.
func TestUnitStateWriteLock(t *testing.T) {
	w := newWrites()
	other := kernel.NewULID()
	for _, tc := range []struct {
		name  string
		locks []model.Lock
		want  string
	}{
		{"no lock", nil, `{}`},
		{"another run's", []model.Lock{statetest.LockOf("x", model.Exclusive, other)}, `{"ID":"x"}`},
		{"another ID", []model.Lock{statetest.LockOf("y", model.Exclusive, w.run)}, `{"ID":"y"}`},
		{"shared", []model.Lock{statetest.LockOf("x", model.Shared, w.run)}, `{"ID":"x"}`},
	} {
		w.m.Held[w.target] = tc.locks
		_, err := w.write(t, plain, "")
		c, ok := errors.AsType[*lock.Conflict](err)
		if !ok || string(c.Holder.Info) != tc.want {
			t.Errorf("%s: %v", tc.name, err)
		}
		if len(w.b.Contents) != 0 {
			t.Errorf("%s: wrote %v", tc.name, w.b.ByState())
		}
	}
	if (&lock.Conflict{}).Error() != "state: the workspace holds no lock" {
		t.Errorf("no holder: %v", &lock.Conflict{})
	}

	w.m.Held[w.target] = []model.Lock{statetest.LockOf("x", model.Exclusive, w.run)}
	w.b.OnPut = func() { w.m.Held[w.target] = []model.Lock{statetest.LockOf("z", model.Exclusive, other)} }
	_, err := w.write(t, plain, "")
	if c, ok := errors.AsType[*lock.Conflict](err); !ok || c.Holder.ID != "z" {
		t.Errorf("a lock lost while streaming: %v", err)
	}
	if got := w.b.ByState(); len(got["deleting"]) != 1 || len(got) != 1 ||
		len(w.m.CurrentVersions) != 0 {
		t.Errorf("a lock lost while streaming left %v and %v", got, w.m.CurrentVersions)
	}
}

// TestUnitStateWriteDown checks that a failing store or bucket fails the
// write: a failed Put or commit leaves the object pending for the
// cleanup, and a failed delete of a refused body joins the refusal.
func TestUnitStateWriteDown(t *testing.T) {
	for _, tc := range []struct{ store, bucket, body string }{
		{"Locks", "", plain},
		{"", "Put", plain},
		{"Hold", "", plain},
		{"Current", "", plain},
		{"", "Commit", plain},
		{"AddVersion", "", plain},
		{"", "Delete", `[]`},
	} {
		w := newWrites()
		w.m.FailMethod, w.b.FailOn = tc.store, tc.bucket
		_, err := w.write(t, tc.body, "")
		if !errors.Is(err, statetest.ErrDown) {
			t.Errorf("%s%s: %v", tc.store, tc.bucket, err)
		}
		if tc.bucket == "Delete" && !errors.Is(err, ErrState) {
			t.Errorf("a failed delete hides the refusal: %v", err)
		}
		if len(w.m.CurrentVersions) != 0 {
			t.Errorf("%s%s added %v", tc.store, tc.bucket, w.m.CurrentVersions)
		}
	}
	w := newWrites()
	if _, err := w.s.Write(t.Context(), Write{
		Target: w.target, Run: w.run, LockID: "x",
		Body: io.MultiReader(strings.NewReader(`{"version":`), iotest.ErrReader(statetest.ErrDown)),
		Size: 100,
	}); !errors.Is(err, statetest.ErrDown) || len(w.b.Contents) != 0 {
		t.Errorf("a body that fails: %v, %v", err, w.b.ByState())
	}
	w.s.stacks = notFound{}
	if _, err := w.write(t, plain, ""); !errors.Is(err, stacksapi.ErrNotFound) ||
		len(w.b.ByState()["pending"]) != 1 {
		t.Errorf("a deleted stack: %v, %v", err, w.b.ByState())
	}
}

// notFound is a Stacks whose every stack is gone; a write holds a stack
// and calls no other method.
type notFound struct{ port.Stacks }

func (notFound) Hold(context.Context, kernel.AccountID, kernel.ULID) error {
	return stacksapi.ErrNotFound
}

// TestUnitStateRead checks that a read answers the current version and
// its object, and none for a workspace without one; that Latest answers
// its metadata; and that Outputs reads the default workspace's plain
// state's outputs by name, none for a client-encrypted one, which it
// never opens, or for a state without outputs.
func TestUnitStateRead(t *testing.T) {
	w := newWrites()
	ctx := t.Context()
	if _, _, ok, err := w.s.Read(ctx, w.target); ok || err != nil {
		t.Errorf("no version: %v, %v", ok, err)
	}
	if _, ok, err := w.s.Latest(ctx, w.target.Account, w.target.Stack, "blue"); ok || err != nil {
		t.Errorf("Latest of no version: %v, %v", ok, err)
	}
	if out, err := w.s.Outputs(ctx, w.target.Account, w.target.Stack); out != nil || err != nil {
		t.Errorf("Outputs of no version: %v, %v", out, err)
	}
	if _, err := w.write(t, plain, ""); err != nil {
		t.Fatal(err)
	}
	v, r, ok, err := w.s.Read(ctx, w.target)
	if err != nil || !ok {
		t.Fatalf("Read: %v, %v", ok, err)
	}
	got, _ := io.ReadAll(r)
	r.Close()
	if string(got) != plain || v.ID != w.m.CurrentVersions[w.target].ID {
		t.Errorf("Read %+v %s", v, got)
	}
	latest, ok, err := w.s.Latest(ctx, w.target.Account, w.target.Stack, "blue")
	if err != nil || !ok || latest.ID != v.ID || *latest.Serial != 1 {
		t.Errorf("Latest %+v, %v, %v", latest, ok, err)
	}

	w.target.Workspace = stateapi.DefaultWorkspace
	w.m.Held[w.target] = []model.Lock{statetest.LockOf("x", model.Exclusive, w.run)}
	state := `{"version":4,"serial":1,"lineage":"l","resources":[{"outputs":{"no":{}}}],` +
		`"outputs":{"b":{"value":[1,{"c":2}],"type":"number"},` +
		`"a":{"value":"s","type":"string","sensitive":true}},"check_results":null}`
	if _, err := w.write(t, state, ""); err != nil {
		t.Fatal(err)
	}
	out, err := w.s.Outputs(ctx, w.target.Account, w.target.Stack)
	want := []stateapi.Output{
		{Name: "a", Value: json.RawMessage(`"s"`), Sensitive: true},
		{Name: "b", Value: json.RawMessage(`[1,{"c":2}]`)},
	}
	if err != nil || !reflect.DeepEqual(out, want) {
		t.Errorf("Outputs %+v, %v", out, err)
	}
	if _, err := w.write(t, `{"version":4,"serial":2,"lineage":"l"}`, ""); err != nil {
		t.Fatal(err)
	}
	if out, err := w.s.Outputs(ctx, w.target.Account, w.target.Stack); out != nil || err != nil {
		t.Errorf("Outputs of a state without outputs: %v, %v", out, err)
	}
	if _, err := w.write(t, statetest.EncryptedState, ""); err != nil {
		t.Fatal(err)
	}
	w.b.FailOn = "Open"
	if out, err := w.s.Outputs(ctx, w.target.Account, w.target.Stack); out != nil || err != nil {
		t.Errorf("Outputs of a client-encrypted state: %v, %v", out, err)
	}
}

// TestUnitStateReadDown checks that a failing store or bucket fails a
// read, and that a stored state whose outputs do not decode fails
// Outputs.
func TestUnitStateReadDown(t *testing.T) {
	w := newWrites()
	ctx := t.Context()
	w.target.Workspace = stateapi.DefaultWorkspace
	w.m.Held[w.target] = []model.Lock{statetest.LockOf("x", model.Exclusive, w.run)}
	if _, err := w.write(t, plain, ""); err != nil {
		t.Fatal(err)
	}
	w.m.FailMethod = "Current"
	if _, _, _, err := w.s.Read(ctx, w.target); !errors.Is(err, statetest.ErrDown) {
		t.Errorf("Read with Current down: %v", err)
	}
	if _, err := w.s.Outputs(ctx, w.target.Account, w.target.Stack); !errors.Is(err, statetest.ErrDown) {
		t.Errorf("Outputs with Current down: %v", err)
	}
	w.m.FailMethod, w.b.FailOn = "", "Open"
	if _, _, _, err := w.s.Read(ctx, w.target); !errors.Is(err, statetest.ErrDown) {
		t.Errorf("Read with Open down: %v", err)
	}
	if _, err := w.s.Outputs(ctx, w.target.Account, w.target.Stack); !errors.Is(err, statetest.ErrDown) {
		t.Errorf("Outputs with Open down: %v", err)
	}
	w.b.FailOn = ""
	for _, stored := range []string{`[]`, `{"a":`, `{"a":1,"outputs":`, `{"outputs":[1]}`} {
		w.b.Contents["states/"+w.m.CurrentVersions[w.target].Key] = []byte(stored)
		if _, err := w.s.Outputs(ctx, w.target.Account, w.target.Stack); err == nil {
			t.Errorf("Outputs of %q", stored)
		}
	}
}
