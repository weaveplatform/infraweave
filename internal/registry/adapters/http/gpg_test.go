package registryhttp_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/page"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/problem"
	"github.com/weaveplatform/infraweave/internal/platform/httpkit/strict"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	registryhttp "github.com/weaveplatform/infraweave/internal/registry/adapters/http"
	"github.com/weaveplatform/infraweave/internal/registry/core/gpg"
	"github.com/weaveplatform/infraweave/internal/registry/core/port"
)

// gpgKeys keeps GPG keys in memory by long key ID, newest last, failing
// every call when down.
type gpgKeys struct {
	rows []port.GPGKey
	down bool
}

func (s *gpgKeys) err() error {
	if s.down {
		return errDown
	}
	return nil
}

func (s *gpgKeys) CreateKey(_ context.Context, k port.GPGKey) error {
	for _, r := range s.rows {
		switch {
		case r.KeyID == k.KeyID:
			return port.ErrKeyInUse
		case r.Name == k.Name:
			return port.ErrNameInUse
		}
	}
	s.rows = append(s.rows, k)
	return s.err()
}

func (s *gpgKeys) PurgeKeys(context.Context, kernel.AccountID, int) (bool, error) {
	return true, s.err()
}

func (s *gpgKeys) Key(_ context.Context, _ kernel.AccountID, keyID string, _ port.Lock) (port.GPGKey, error) {
	for _, r := range s.rows {
		if r.KeyID == keyID {
			return r, s.err()
		}
	}
	return port.GPGKey{}, port.ErrNotFound
}

func (s *gpgKeys) Resolve(ctx context.Context, acct kernel.AccountID, keyID string) (port.GPGKey, error) {
	return s.Key(ctx, acct, strings.ToUpper(keyID), port.NoLock)
}

func (s *gpgKeys) WriteKey(_ context.Context, k port.GPGKey, prior int64) error {
	for i, r := range s.rows {
		if r.KeyID == k.KeyID && r.Version == prior {
			s.rows[i] = k
			return s.err()
		}
	}
	return kernel.ErrStale
}

func (s *gpgKeys) Keys(_ context.Context, _ kernel.AccountID, from port.KeyPosition, limit int) ([]port.GPGKey, error) {
	out := []port.GPGKey{}
	for _, r := range slices.Backward(s.rows) {
		if from.CreatedAt.IsZero() || r.CreatedAt.Before(from.CreatedAt) {
			out = append(out, r)
		}
	}
	return out[:min(len(out), limit)], s.err()
}

// gpgServer is a partial serving keys alone, its keys stamped a second
// apart.
func gpgServer() (registryhttp.Server, *gpgKeys) {
	store := &gpgKeys{}
	clock := time.Unix(1797875740, 0)
	keys := gpg.New(store, db{}, func() time.Time {
		clock = clock.Add(time.Second)
		return clock
	})
	return registryhttp.New(nil, nil, nil, nil, registryhttp.Attached{}, "").WithKeys(keys), store
}

func armour(t *testing.T, name string) string {
	t.Helper()
	b, err := repofiles.Read(t, "internal/registry/core/gpg/testdata/"+name+".asc")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// TestUnitGPGKeyRoutes registers two keys, lists them newest first in
// pages, describes one under its ETag, by replacement and by merge
// patch, and revokes it once.
func TestUnitGPGKeyRoutes(t *testing.T) {
	ctx := kernel.WithPrincipal(t.Context(), kernel.Principal{AccountID: kernel.NewAccountID(), Login: "admin", Source: "api", Identity: "admin"})
	srv, _ := gpgServer()
	for name, file := range map[string]string{"primary": "primary-signs", "subkey": "subkey-signs"} {
		if _, err := srv.GpgKeyCreate(ctx, api.GpgKeyCreateRequestObject{
			Body: &api.GpgKeyCreateRequest{Name: name, AsciiArmor: armour(t, file)},
		}); err != nil {
			t.Fatal(err)
		}
	}
	res, err := srv.GpgKeys(ctx, api.GpgKeysRequestObject{Params: api.GpgKeysParams{Limit: new(api.Limit(1))}})
	if err != nil {
		t.Fatal(err)
	}
	first := res.(api.GpgKeys200JSONResponse).Body
	if len(first.Items) != 1 || first.NextCursor == nil {
		t.Fatalf("first page = %+v", first)
	}
	res, err = srv.GpgKeys(ctx, api.GpgKeysRequestObject{Params: api.GpgKeysParams{Cursor: first.NextCursor}})
	if err != nil {
		t.Fatal(err)
	}
	second := res.(api.GpgKeys200JSONResponse).Body
	if len(second.Items) != 1 || second.NextCursor != nil || second.Items[0].Id == first.Items[0].Id {
		t.Errorf("second page = %+v after %+v", second, first)
	}

	const id = "541EC2D1D961DF30"
	put, err := srv.GpgKeyUpdate(ctx, api.GpgKeyUpdateRequestObject{
		GpgKeyId: id, Params: api.GpgKeyUpdateParams{IfMatch: new(strict.ETag(1))},
		Body: &api.GpgKeyUpdateRequest{Description: new("releases")},
	})
	if err != nil || *put.(api.GpgKeyUpdate200JSONResponse).Body.Description != "releases" ||
		*put.(api.GpgKeyUpdate200JSONResponse).Headers.ETag != strict.ETag(2) {
		t.Fatalf("update = %+v, %v", put, err)
	}
	if _, err := srv.GpgKeyUpdate(ctx, api.GpgKeyUpdateRequestObject{GpgKeyId: id}); err != nil {
		t.Errorf("an update without a body = %v", err)
	}
	patched, err := srv.GpgKeyPatch(ctx, api.GpgKeyPatchRequestObject{
		GpgKeyId: id, Body: &api.MergePatch{"description": "patched"},
	})
	if err != nil || *patched.(api.GpgKeyPatch200JSONResponse).Body.Description != "patched" {
		t.Errorf("patch = %+v, %v", patched, err)
	}
	if _, err := srv.GpgKeyPatch(ctx, api.GpgKeyPatchRequestObject{GpgKeyId: id}); err != nil {
		t.Errorf("an empty patch = %v", err)
	}
	rev, err := srv.GpgKeyRevoke(ctx, api.GpgKeyRevokeRequestObject{GpgKeyId: id})
	if v := rev.(api.GpgKeyRevoke200JSONResponse).Body; err != nil || *v.RevokedBy != "admin" || v.RevokedAt == nil {
		t.Errorf("revoke = %+v, %v", rev, err)
	}
	_, err = srv.GpgKeyRevoke(ctx, api.GpgKeyRevokeRequestObject{GpgKeyId: id})
	if pe, ok := errors.AsType[*problem.Error](err); !ok || pe.Problem.Status != 409 ||
		pe.Problem.Detail != "key already revoked by admin" {
		t.Errorf("a second revoke = %v, want 409", err)
	}
}

// TestUnitGPGKeyRefusals answers armour that is no public key at
// /asciiArmor without the armour, a key or a name in use 409 in the
// reference's words, an unknown key 404 and a foreign cursor 400.
func TestUnitGPGKeyRefusals(t *testing.T) {
	ctx := kernel.WithPrincipal(t.Context(), kernel.Principal{AccountID: kernel.NewAccountID(), Login: "admin", Source: "api", Identity: "admin"})
	srv, store := gpgServer()
	create := func(name, armor string) error {
		_, err := srv.GpgKeyCreate(ctx, api.GpgKeyCreateRequestObject{
			Body: &api.GpgKeyCreateRequest{Name: name, AsciiArmor: armor},
		})
		return err
	}
	if err := create("release", armour(t, "primary-signs")); err != nil {
		t.Fatal(err)
	}
	private := "-----BEGIN PGP PRIVATE KEY BLOCK-----\n\nxcLYBGVz\n-----END PGP PRIVATE KEY BLOCK-----\n"
	for armor, want := range map[string]string{
		private:     "the armour holds a private key; register the public key alone",
		"not a key": "could not parse the key: openpgp: invalid argument: no armored data found",
	} {
		inv, ok := errors.AsType[*kernel.Invalid](create("other", armor))
		if !ok || len(inv.Errors) != 1 || inv.Errors[0].Pointer != "/asciiArmor" || inv.Errors[0].Message != want {
			t.Errorf("create(%.20q) = %+v, want %q at /asciiArmor", armor, inv, want)
		}
	}
	for name, want := range map[string]string{
		"release": "key with this name already exists in this account",
		"other":   "this key is already in use",
	} {
		file := "subkey-signs"
		if name == "other" {
			file = "primary-signs"
		}
		err := create(name, armour(t, file))
		if pe, ok := errors.AsType[*problem.Error](err); !ok || pe.Problem.Status != 409 || pe.Problem.Detail != want {
			t.Errorf("create(%s) = %v, want 409 %q", name, err, want)
		}
	}
	for name, call := range map[string]func() error{
		"update": func() error {
			_, err := srv.GpgKeyUpdate(ctx, api.GpgKeyUpdateRequestObject{GpgKeyId: "0000000000000000"})
			return err
		},
		"patch": func() error {
			_, err := srv.GpgKeyPatch(ctx, api.GpgKeyPatchRequestObject{GpgKeyId: "0000000000000000"})
			return err
		},
		"revoke": func() error {
			_, err := srv.GpgKeyRevoke(ctx, api.GpgKeyRevokeRequestObject{GpgKeyId: "0000000000000000"})
			return err
		},
	} {
		if got := status(call()); got != 404 {
			t.Errorf("%s of an unknown key answers %d, want 404", name, got)
		}
	}
	notAKey, err := page.Encode("gpg-keys", kernel.Cursor[time.Time]{Key: time.Now(), ID: "nope"})
	if err != nil {
		t.Fatal(err)
	}
	for _, cursor := range []string{"nope", notAKey} {
		_, err := srv.GpgKeys(ctx, api.GpgKeysRequestObject{Params: api.GpgKeysParams{Cursor: new(cursor)}})
		if got := status(err); got != 400 {
			t.Errorf("cursor %q answers %d, want 400", cursor, got)
		}
	}
	store.down = true
	if _, err := srv.GpgKeys(ctx, api.GpgKeysRequestObject{}); !errors.Is(err, errDown) {
		t.Errorf("list when the store fails = %v, want its error", err)
	}
}

// TestUnitGPGKeyRoutesUnauthenticated answers 401 from every route to a
// request with no principal.
func TestUnitGPGKeyRoutesUnauthenticated(t *testing.T) {
	ctx := t.Context()
	srv, _ := gpgServer()
	for name, call := range map[string]func() error{
		"list": func() error { _, err := srv.GpgKeys(ctx, api.GpgKeysRequestObject{}); return err },
		"create": func() error {
			_, err := srv.GpgKeyCreate(ctx, api.GpgKeyCreateRequestObject{})
			return err
		},
		"update": func() error {
			_, err := srv.GpgKeyUpdate(ctx, api.GpgKeyUpdateRequestObject{})
			return err
		},
		"patch": func() error {
			_, err := srv.GpgKeyPatch(ctx, api.GpgKeyPatchRequestObject{})
			return err
		},
		"revoke": func() error {
			_, err := srv.GpgKeyRevoke(ctx, api.GpgKeyRevokeRequestObject{})
			return err
		},
	} {
		if got := status(call()); got != 401 {
			t.Errorf("%s answers %d, want 401", name, got)
		}
	}
}
