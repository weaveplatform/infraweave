package version

import (
	"bytes"
	"context"
	"crypto/fips140"
	"crypto/md5" //nolint:gosec // checks a body against its Content-MD5; the SHA-256 is recorded
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"slices"
	"strings"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	stateapi "github.com/weaveplatform/infraweave/internal/state/api"
	"github.com/weaveplatform/infraweave/internal/state/core/lock"
	"github.com/weaveplatform/infraweave/internal/state/core/model"
	"github.com/weaveplatform/infraweave/internal/state/core/port"
)

// Deps are what the version service takes: DB, which it opens its
// transactions on; Store; Stacks, which holds a stack while a version of
// its state is written; and Objects, which hold each version's object.
type Deps struct {
	DB      tx.Beginner
	Store   port.Store
	Stacks  port.Stacks
	Objects port.Objects
}

// Service writes and reads state versions.
type Service struct {
	db      tx.Beginner
	store   port.Store
	stacks  port.Stacks
	objects port.Objects
}

// New returns the service over d.
func New(d Deps) *Service {
	return &Service{db: d.DB, store: d.Store, stacks: d.Stacks, objects: d.Objects}
}

// DefaultMaxSize is state.max_size's default, the largest state version
// in bytes a write may carry.
//
// ref: decision 0010 § "Writing a version"
const DefaultMaxSize = 512 << 20

// ErrMD5 reports a body that does not match the Content-MD5 sent with
// it.
var ErrMD5 = errors.New("state: the body does not match its Content-MD5")

// Write is a state version Run sends to its target's workspace: LockID
// is the ID of the lock it writes under, Body its Size bytes, and
// ContentMD5 the Content-MD5 header sent with it, empty for none.
type Write struct {
	model.Target
	Run        kernel.ULID
	LockID     string
	Body       io.Reader
	Size       int64
	ContentMD5 string
}

// Write stores w's body as the new current version of its workspace,
// sealed in its own object of the states store, and answers whether it
// added one: a body whose SHA-256 is the current version's adds none. It
// answers a *Conflict, storing nothing, when w's run does not hold the
// workspace's exclusive lock under w's ID, checked before the body
// streams and again as the version commits; ErrMD5 for a body that does
// not match its Content-MD5, which goes unchecked under fips140=only,
// where Go refuses MD5; and ErrState for a body that is no state. A
// stream that fails leaves its object pending for blob.expire.
//
// ref: decision 0010 § "Writing a version"
func (s *Service) Write(ctx context.Context, w Write) (bool, error) {
	held, err := s.store.Locks(ctx, w.Target)
	if err != nil {
		return false, err //nolint:wrapcheck // the store names the read
	}
	if c := writer(held, w); c != nil {
		return false, c
	}
	v := model.Version{Version: stateapi.Version{
		ID: kernel.NewULID(), Stack: w.Stack, Workspace: w.Workspace, Run: &w.Run,
	}}
	v.Key = Key(w.Target, v.ID)
	if err := s.put(ctx, w, &v); err != nil {
		return false, err
	}
	return s.commit(ctx, w, v)
}

// Key is the key of t's version id's object in the states store:
// the workspace's name is hashed, so any name makes a key the store takes.
func Key(t model.Target, id kernel.ULID) string {
	return fmt.Sprintf("%s/%s/%x/%s", t.Account, t.Stack, sha256.Sum256([]byte(t.Workspace)), id)
}

// put streams w's body into v's object, recording its size, SHA-256 and
// what the body says of itself in v. A body that fails its Content-MD5 or
// is no state has its object deleted.
func (s *Service) put(ctx context.Context, w Write, v *model.Version) error {
	body := w.Body
	var sum hash.Hash
	if w.ContentMD5 != "" && !fips140.Enforced() {
		sum = md5.New() //nolint:gosec // checks a body against its Content-MD5; the SHA-256 is recorded
		body = io.TeeReader(body, sum)
	}
	sc := NewScanner(body)
	obj, err := s.objects.Put(ctx, objectstore.States, v.Key, sc, w.Size)
	m, scanErr := sc.Result(err)
	if err != nil {
		return err //nolint:wrapcheck // the objects name the key
	}
	if sum != nil {
		if sent, err := base64.StdEncoding.DecodeString(w.ContentMD5); err != nil ||
			!bytes.Equal(sent, sum.Sum(nil)) {
			scanErr = ErrMD5
		}
	}
	if scanErr != nil {
		return errors.Join(scanErr, tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
			return s.objects.Delete(ctx, objectstore.States, v.Key)
		}))
	}
	v.Size, v.SHA256 = obj.Size, obj.SHA256[:]
	v.Serial, v.Lineage, v.ClientEncrypted = m.Serial, m.Lineage, m.Encrypted
	return nil
}

// commit makes v the current version of w's workspace in one
// transaction under its stack's hold and its workspace's row lock: the
// object goes live, the version row goes in and the workspace points at
// it. A run that no longer holds the lock, or a body the current version
// already has, has the object deleted instead.
func (s *Service) commit(ctx context.Context, w Write, v model.Version) (bool, error) {
	var (
		refused *lock.Conflict
		added   bool
	)
	//nolint:wrapcheck // each step in the transaction names itself
	err := tx.Do(ctx, s.db, tx.Options{}, func(ctx context.Context) error {
		refused, added = nil, false
		if err := s.stacks.Hold(ctx, w.Account, w.Stack); err != nil {
			return err
		}
		if _, err := s.store.LockWorkspace(ctx, w.Target); err != nil {
			return err
		}
		held, err := s.store.Locks(ctx, w.Target)
		if err != nil {
			return err
		}
		cur, ok, err := s.store.Current(ctx, w.Target)
		if err != nil {
			return err
		}
		refused = writer(held, w)
		if refused != nil || (ok && bytes.Equal(cur.SHA256, v.SHA256)) {
			return s.objects.Delete(ctx, objectstore.States, v.Key)
		}
		if err := s.objects.Commit(ctx, objectstore.States, v.Key); err != nil {
			return err
		}
		added = true
		return s.store.AddVersion(ctx, w.Account, v)
	})
	switch {
	case err != nil:
		return false, err //nolint:wrapcheck // each step in the transaction names itself
	case refused != nil:
		return false, refused
	}
	return added, nil
}

// writer is the conflict that refuses w unless held has an exclusive lock
// of w's run with w's ID: it names the holder of held, or no lock when
// none is held.
func writer(held []model.Lock, w Write) *lock.Conflict {
	for _, l := range held {
		if l.ID == w.LockID && l.Run == w.Run && l.Mode == model.Exclusive {
			return nil
		}
	}
	if len(held) == 0 {
		return lock.NoHolder()
	}
	return &lock.Conflict{Holder: model.Holder(held)}
}

// Read opens the current version of t's workspace, false when the
// workspace has none or does not exist. The caller closes the contents,
// which stream unsealed.
//
// ref: decision 0010 § "Reading"
func (s *Service) Read(ctx context.Context, t model.Target) (model.Version, io.ReadCloser, bool, error) {
	v, ok, err := s.store.Current(ctx, t)
	if err != nil || !ok {
		return model.Version{}, nil, false, err //nolint:wrapcheck // the store names the read
	}
	r, err := s.objects.Open(ctx, objectstore.States, v.Key)
	if err != nil {
		return model.Version{}, nil, false, err //nolint:wrapcheck // the objects name the key
	}
	return v, r, true, nil
}

// Latest reads the metadata of the current version of acct's stack's
// workspace, false when the workspace has none.
func (s *Service) Latest(ctx context.Context, acct kernel.AccountID, stack kernel.ULID, workspace string) (stateapi.Version, bool, error) {
	v, ok, err := s.store.Current(ctx, model.Target{Account: acct, Stack: stack, Workspace: workspace})
	return v.Version, ok, err //nolint:wrapcheck // the store names the read
}

// Outputs reads the root module outputs of the current version of acct's
// stack's default workspace, by name: none when it has no version or the
// version is client-encrypted, whose body the server never parses.
func (s *Service) Outputs(ctx context.Context, acct kernel.AccountID, stack kernel.ULID) ([]stateapi.Output, error) {
	t := model.Target{Account: acct, Stack: stack, Workspace: stateapi.DefaultWorkspace}
	v, ok, err := s.store.Current(ctx, t)
	if err != nil || !ok || v.ClientEncrypted {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	r, err := s.objects.Open(ctx, objectstore.States, v.Key)
	if err != nil {
		return nil, err //nolint:wrapcheck // the objects name the key
	}
	defer r.Close()
	out, err := outputs(r)
	if err != nil {
		return nil, fmt.Errorf("state: read the outputs of version %s: %w", v.ID, err)
	}
	return out, nil
}

// outputs reads a state's outputs, decoding the outputs member alone so
// the rest of a large state streams past.
func outputs(r io.Reader) ([]stateapi.Output, error) {
	dec := json.NewDecoder(r)
	if err := open(dec); err != nil {
		return nil, err
	}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return nil, err //nolint:wrapcheck // the decoder names the offset
		}
		if k != "outputs" {
			if err := skip(dec); err != nil {
				return nil, err
			}
			continue
		}
		var byName map[string]struct {
			Value     json.RawMessage `json:"value"`
			Sensitive bool            `json:"sensitive"`
		}
		if err := dec.Decode(&byName); err != nil {
			return nil, err //nolint:wrapcheck // as above
		}
		out := make([]stateapi.Output, 0, len(byName))
		for name, o := range byName {
			out = append(out, stateapi.Output{Name: name, Value: o.Value, Sensitive: o.Sensitive})
		}
		slices.SortFunc(
			out,
			func(a, b stateapi.Output) int { return strings.Compare(a.Name, b.Name) },
		)
		return out, nil
	}
	return nil, nil
}
