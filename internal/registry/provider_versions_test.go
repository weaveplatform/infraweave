package registry

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/crypt/kek"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/blobs"
	objectfs "github.com/weaveplatform/infraweave/internal/platform/objectstore/fs"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/internal/registry/core/gpg"
)

// publisher is an account of one space, team, in which every principal
// holds every action.
type publisher struct {
	accessapi.Spaces
	accessapi.Authorizer
	team kernel.ULID
}

func (p publisher) Find(_ context.Context, _ kernel.AccountID, slug string) (kernel.ULID, error) {
	if slug != "team" {
		return kernel.ULID{}, accessapi.ErrNoSpace
	}
	return p.team, nil
}

func (publisher) Hold(context.Context, kernel.AccountID, kernel.ULID) error { return nil }

func (p publisher) Slugs(context.Context, kernel.AccountID) (map[kernel.ULID]string, error) {
	return map[kernel.ULID]string{p.team: "team"}, nil
}

func (publisher) Authorize(context.Context, kernel.Principal, accessapi.Action, kernel.ULID) (bool, error) {
	return true, nil
}

func (publisher) Actions(context.Context, kernel.Principal, kernel.ULID) ([]accessapi.Action, error) {
	all := accessapi.Actions()
	out := make([]accessapi.Action, 0, len(all))
	for _, a := range all {
		out = append(out, a.Action)
	}
	return out, nil
}

// uploadsHarness is the registry domain's API partial on a migrated
// PostgreSQL, with the modules object store on the fs driver, over one
// provider, widgets, and the fixture key that signs its versions.
type uploadsHarness struct {
	db      *pgxpool.Pool
	d       *Domain
	objects *blobs.Objects
	reaper  *blobs.Reaper
	q       *queue.Queue
	ctx     context.Context
	acct    kernel.AccountID
}

func newUploadsHarness(t *testing.T, settings Settings) uploadsHarness {
	t.Helper()
	db, err := pgxpool.New(t.Context(), sqltest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	provider, err := kek.NewLocal(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	keys, err := crypt.Load(t.Context(), db, provider)
	if err != nil {
		t.Fatal(err)
	}
	c := objectstore.Defaults()
	c.Driver, c.FS.Root, c.FS.URL = objectstore.DriverFS, t.TempDir(), "http://infraweave.test"
	raw, err := objectstore.New(c, func(string) (objectstore.Bucket, error) { return objectfs.New(c.FS, keys) })
	if err != nil {
		t.Fatal(err)
	}
	q := queue.New(db)
	objects := blobs.New(db, q, objectstore.WriterOnly(raw), keys, c)
	access := publisher{team: kernel.NewULID()}
	d := New(Deps{
		DB: db, Keys: keys, Spaces: access, Authz: access, Pools: anyPool{},
		Objects: objects, Queue: q, Settings: settings,
	})
	acct := kernel.NewAccountID()
	p := kernel.Principal{AccountID: acct, Login: "publisher", Source: "api", Identity: "admin"}
	ctx := kernel.WithPrincipal(t.Context(), p)
	if _, err := d.API().TerraformProviderCreate(ctx, api.TerraformProviderCreateRequestObject{
		Body: &api.TerraformProviderCreateRequest{Type: "widgets", Space: "team"},
	}); err != nil {
		t.Fatal(err)
	}
	armor, err := repofiles.Read(t, "internal/registry/core/gpg/testdata/subkey-signs.asc")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.keys.Create(ctx, p, gpg.CreateInput{Name: "release", Armor: string(armor)}); err != nil {
		t.Fatal(err)
	}
	return uploadsHarness{
		db: db, d: d, objects: objects, reaper: blobs.NewReaper(db, q, raw), q: q, ctx: ctx, acct: acct,
	}
}

// create creates the draft number of widgets and answers its ID.
func (h uploadsHarness) create(t *testing.T, number string) (string, error) {
	t.Helper()
	r, err := h.d.API().TerraformProviderVersionCreate(h.ctx, api.TerraformProviderVersionCreateRequestObject{
		Body: &api.TerraformProviderVersionCreateRequest{Provider: "widgets", Input: api.TerraformProviderVersionInput{
			Number: number, ProtocolVersions: []string{"6.0"}, SigningKeyId: "B50361E549F7E95C",
			ShaSumsFileSHA: hexSum("sums " + number), ShaSumsFileSize: 10,
			SignatureFileSHA: hexSum("signature " + number), SignatureFileSize: 20,
		}},
	})
	if err != nil {
		return "", err
	}
	created, ok := r.(api.TerraformProviderVersionCreate201JSONResponse)
	if !ok {
		t.Fatalf("create answered %T", r)
	}
	return created.Body.Version.Id, nil
}

// register registers linux/amd64 on version id with an archive of size
// bytes whose SHA-256 is sum's.
func (h uploadsHarness) register(id, sum string, size int64) error {
	_, err := h.d.API().TerraformProviderVersionRegisterPlatformV2(h.ctx,
		api.TerraformProviderVersionRegisterPlatformV2RequestObject{
			TerraformProviderVersionId: id,
			Body: &api.TerraformProviderVersionPlatformInput{
				Os: "linux", Architecture: "amd64", ArchiveChecksum: sum, ArchiveSize: size,
				BinaryChecksum: hexSum("binary"),
			},
		})
	return err //nolint:wrapcheck // the test reads the error as it is
}

// row is an upload's row in blob_objects.
type row struct {
	key, state string
	size       int64
	sum        string
}

// rows are the blob_objects rows of the harness's account, by key.
func (h uploadsHarness) rows(t *testing.T) map[string]row {
	t.Helper()
	r, err := h.db.Query(t.Context(), `SELECT key, state, size, encode(sha256, 'hex') FROM blob_objects
		WHERE store = 'modules' AND key LIKE $1`, h.acct.String()+"/%")
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	out := map[string]row{}
	for r.Next() {
		var x row
		if err := r.Scan(&x.key, &x.state, &x.size, &x.sum); err != nil {
			t.Fatal(err)
		}
		out[x.key] = x
	}
	if err := r.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func hexSum(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// TestAccProviderVersionUploads drives the domain's API partial on
// PostgreSQL and the fs driver, with the largest platform archive at
// 1,024 bytes, and reads blob_objects to see what each write declared:
// a platform over the limit declares nothing, and one at it declares a
// pending upload of its size and SHA-256; a deleted draft's uploads leave
// with it.
//
// ref: decision 0014 § "Settings", § "Provider versions"; decision 0005 § "Object storage"
func TestAccProviderVersionUploads(t *testing.T) {
	settings := DefaultSettings()
	settings.Providers.MaxArchiveSize = 1024
	h := newUploadsHarness(t, settings)
	id, err := h.create(t, "1.2.0")
	if err != nil {
		t.Fatal(err)
	}
	before := h.rows(t)
	if len(before) != 2 {
		t.Fatalf("a draft declares %d uploads, want its SHA256SUMS file and signature: %v", len(before), before)
	}
	over := hexSum("over")
	var invalid *kernel.Invalid
	if err := h.register(id, over, 1025); !errors.As(err, &invalid) || invalid.Errors[0].Pointer != "/archiveSize" {
		t.Errorf("a platform of 1,025 bytes = %v, want a refusal at /archiveSize", err)
	}
	if got := h.rows(t); len(got) != len(before) {
		t.Errorf("a refused platform left %d rows, want the draft's %d: %v", len(got), len(before), got)
	}
	at := hexSum("at the limit")
	if err := h.register(id, at, 1024); err != nil {
		t.Fatal(err)
	}
	declared := 0
	for key, r := range h.rows(t) {
		if _, ok := before[key]; ok {
			continue
		}
		declared++
		if r.state != "pending" || r.size != 1024 || r.sum != at {
			t.Errorf("the platform's upload is %+v, want pending, 1024 bytes and SHA-256 %s", r, at)
		}
	}
	if declared != 1 {
		t.Errorf("a platform declared %d uploads, want 1", declared)
	}

	// A deleted draft's objects leave with it.
	if _, err := h.d.API().TerraformProviderVersionDelete(h.ctx, api.TerraformProviderVersionDeleteRequestObject{
		TerraformProviderVersionId: id,
	}); err != nil {
		t.Fatal(err)
	}
	for key, r := range h.rows(t) {
		if r.state != "deleting" {
			t.Errorf("after the draft's delete, %s is %s, want deleting or gone", key, r.state)
		}
	}
}

// TestAccProviderVersionUploadsKept ages every upload past blob.expire's
// 24 hours: a draft's checksum files and platform archive stay pending, as
// the draft keeps them, and a refused create's uploads are not kept; and
// deleting the draft's provider deletes them.
//
// ref: decision 0005 § "Object storage"; decision 0014 § "Storage"
func TestAccProviderVersionUploadsKept(t *testing.T) {
	h := newUploadsHarness(t, DefaultSettings())
	id, err := h.create(t, "1.3.0")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.register(id, hexSum("archive"), 10); err != nil {
		t.Fatal(err)
	}
	draft := h.rows(t)
	if _, err := h.create(t, "1.3.0"); err == nil {
		t.Fatal("a second 1.3.0 was created")
	}
	if _, err := h.db.Exec(t.Context(), `UPDATE blob_objects SET created_at = now() - interval '25 hours'
		WHERE key LIKE $1`, h.acct.String()+"/%"); err != nil {
		t.Fatal(err)
	}
	if _, err := h.reaper.Expire(t.Context(), 100); err != nil {
		t.Fatal(err)
	}
	pending := 0
	for key, r := range h.rows(t) {
		_, kept := draft[key]
		switch {
		case kept && r.state != "pending":
			t.Errorf("the draft's upload %s is %s after blob.expire, want pending", key, r.state)
		case !kept && r.state == "pending":
			t.Errorf("a refused create's upload %s is still pending after blob.expire", key)
		case kept:
			pending++
		}
	}
	if pending != 3 {
		t.Errorf("%d of the draft's uploads are pending, want its 3", pending)
	}

	if _, err := h.d.API().TerraformProviderDelete(h.ctx, api.TerraformProviderDeleteRequestObject{
		TerraformProviderId: "widgets",
	}); err != nil {
		t.Fatal(err)
	}
	for key, r := range h.rows(t) {
		if r.state != "deleting" {
			t.Errorf("after its provider's delete, the draft's upload %s is %s, want deleting or gone", key, r.state)
		}
	}
}
