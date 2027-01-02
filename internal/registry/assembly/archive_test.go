package assembly

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
	"github.com/weaveplatform/infraweave/internal/platform/crypt/kek"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/blobs"
	objectfs "github.com/weaveplatform/infraweave/internal/platform/objectstore/fs"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/module"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
)

// archiveHarness is a registry domain with the modules object store on
// the fs driver and the job queue, over one module whose project root is
// root and whose repository's tree is files.
type archiveHarness struct {
	db      *pgxpool.Pool
	d       *Domain
	src     *sources
	objects *blobs.Objects
	raw     objectstore.Store
	q       *queue.Queue
	acct    kernel.AccountID
	module  kernel.ULID
}

func newArchiveHarness(t *testing.T, root string, files fstest.MapFS, settings Settings, opts ...func(*Deps)) archiveHarness {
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
	access := oneSpace{team: kernel.NewULID()}
	acct := kernel.AccountID{ULID: kernel.NewULID()}
	deps := Deps{
		DB: db, Keys: keys, Spaces: access, Authz: access, Pools: anyPool{},
		Objects: objects, Queue: q, Settings: settings,
		Events: testEvents(t, db), CheckFacts: runFacts{}, PolicySpaces: spaceFacts{}, Triggers: &releaseTriggers{},
		Owners: acme(acct), Stacks: heldStacks{}, PublicURL: "https://infraweave.example",
	}
	for _, o := range opts {
		o(&deps)
	}
	d := New(deps)
	ms := module.Settings{Branch: "main", Space: "team"}
	if root != "" {
		ms.ProjectRoot = &root
	}
	m, err := d.svc.Create(t.Context(), kernel.Principal{AccountID: acct, Source: "api", Identity: "admin"}, module.CreateInput{
		Provider: "GIT", Repository: "terraform-aws-vpc", Settings: ms,
	})
	if err != nil {
		t.Fatal(err)
	}
	src := &sources{files: files}
	d.BindSources(src)
	return archiveHarness{db: db, d: d, src: src, objects: objects, raw: raw, q: q, acct: acct, module: m.ID}
}

// release creates version n of the harness's module.
func (h archiveHarness) release(t *testing.T, n string) registryapi.Version {
	t.Helper()
	v, err := h.d.Modules().CreateVersion(t.Context(), registryapi.NewVersion{
		Account: h.acct, Module: h.module, Number: n,
	})
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// archiveJob is the domain's registration of the archive job.
func (h archiveHarness) archiveJob(t *testing.T) queue.Registration {
	t.Helper()
	for _, r := range h.d.Jobs() {
		if r.Kind.Name == "registry.archive" {
			if r.Options.Feature != "modules" {
				t.Errorf("the archive job's feature is %q, want modules", r.Options.Feature)
			}
			return r
		}
	}
	t.Fatal("the domain registers no registry.archive job")
	return queue.Registration{}
}

// claim claims the queued archive job.
func (h archiveHarness) claim(t *testing.T, r queue.Registration) queue.Job {
	t.Helper()
	jobs, err := h.q.Claim(t.Context(), r.Kind.Queue, []string{r.Kind.Name}, 1, time.Minute, "test")
	if err != nil || len(jobs) != 1 {
		t.Fatalf("Claim = %v, %v; want one archive job", jobs, err)
	}
	return jobs[0]
}

// state is the state of acct's module's version id.
func (h archiveHarness) state(t *testing.T, id kernel.ULID) version.Version {
	t.Helper()
	v, err := h.d.ver.Version(t.Context(), h.acct, h.module, id)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// key is where a version's archive is stored.
//
// ref: decision 0014 § "Module protocol"
func (h archiveHarness) key(id kernel.ULID) string {
	return h.acct.String() + "/" + h.module.String() + "/" + id.String() + ".tar.gz"
}

// entry is one entry of an archive.
type entry struct {
	name, link string
	typ        byte
}

// entries reads the archive at key.
func (h archiveHarness) entries(t *testing.T, key string) ([]entry, []byte) {
	t.Helper()
	r, err := h.objects.Open(t.Context(), objectstore.Modules, key)
	if err != nil {
		t.Fatalf("Open(%s) = %v", key, err)
	}
	defer r.Close()
	raw, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("the archive is not gzipped: %v", err)
	}
	tr := tar.NewReader(gz)
	var out []entry
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("the archive is not a tarball: %v", err)
		}
		out = append(out, entry{name: hdr.Name, link: hdr.Linkname, typ: hdr.Typeflag})
	}
	return out, raw
}

// TestAccAModuleVersionsArchiveIsBuiltOnceFromItsProjectRoot checks that
// the archive job builds a version's archive from its project root, with
// entries at the archive's root, stores it once at its key and makes the
// version ACTIVE, and keeps a symbolic link as a link.
//
// ref: decision 0014 § "Module protocol", "Archive"
func TestAccAModuleVersionsArchiveIsBuiltOnceFromItsProjectRoot(t *testing.T) {
	t.Run("project root", func(t *testing.T) {
		h := newArchiveHarness(t, "network", fstest.MapFS{
			"network/main.tf":                {Data: []byte("terraform {}\n")},
			"network/modules/subnet/main.tf": {Data: []byte("variable \"cidr\" {}\n")},
			"README.md":                      {Data: []byte("# vpc\n")},
		}, DefaultSettings())
		v := h.release(t, "0.1.0")
		r := h.archiveJob(t)
		job := h.claim(t, r)
		if err := r.Handler(t.Context(), job); err != nil {
			t.Fatalf("the archive job = %v", err)
		}
		got := h.state(t, v.ID)
		if got.State != version.StateActive {
			t.Errorf("the version is %s, want ACTIVE", got.State)
		}
		key := h.key(v.ID)
		if got.ArchiveKey != key {
			t.Errorf("the archive's key is %q, want %q", got.ArchiveKey, key)
		}
		es, raw := h.entries(t, key)
		names := make([]string, len(es))
		for i, e := range es {
			names[i] = e.name
		}
		slices.Sort(names)
		if want := []string{"main.tf", "modules/subnet/main.tf"}; !slices.Equal(names, want) {
			t.Errorf("the archive holds %v, want %v", names, want)
		}
		sum := sha256.Sum256(raw)
		var obj objectstore.Object
		if err := tx.Do(t.Context(), h.db, tx.Options{}, func(ctx context.Context) error {
			var err error
			obj, err = h.objects.LockLive(ctx, objectstore.Modules, key)
			return err
		}); err != nil {
			t.Fatalf("the archive is not live: %v", err)
		}
		if obj.Size != int64(len(raw)) || obj.SHA256 != sum {
			t.Errorf("the store reports %d bytes and %x, want %d and %x", obj.Size, obj.SHA256, len(raw), sum)
		}
		if got.ArchiveSize != int64(len(raw)) || got.ArchiveSHA256 != hex.EncodeToString(sum[:]) {
			t.Errorf("the version records %d bytes and %s", got.ArchiveSize, got.ArchiveSHA256)
		}
		trees := h.src.trees
		if err := r.Handler(t.Context(), job); err != nil {
			t.Fatalf("a second delivery of the archive job = %v", err)
		}
		if h.src.trees != trees {
			t.Errorf("a second delivery fetched the tree again")
		}
	})
	t.Run("symbolic link", func(t *testing.T) {
		h := newArchiveHarness(t, "network", fstest.MapFS{
			"network/main.tf": {Data: []byte("terraform {}\n")},
			"network/latest":  {Data: []byte("main.tf"), Mode: fs.ModeSymlink | 0o777},
		}, DefaultSettings())
		v := h.release(t, "0.1.0")
		r := h.archiveJob(t)
		if err := r.Handler(t.Context(), h.claim(t, r)); err != nil {
			t.Fatalf("the archive job = %v", err)
		}
		es, _ := h.entries(t, h.key(v.ID))
		i := slices.IndexFunc(es, func(e entry) bool { return e.name == "latest" })
		if i < 0 || es[i].typ != tar.TypeSymlink || es[i].link != "main.tf" {
			t.Errorf("the archive's entries are %+v, want latest a link to main.tf", es)
		}
	})
}

// TestAccAModuleVersionFailsWhenItsArchiveCannotBeBuilt checks that a
// version whose tree is too large, whose project root is missing, or
// whose symbolic link leaves the project root is FAILED after one run;
// that one whose fetch keeps failing stays PENDING until the job's last
// attempt; and that each leaves no live object, is listed only when
// failed versions are asked for and frees its number.
//
// ref: decision 0014 § "Module versions" (PENDING to FAILED; no reuse)
// TestAccAVersionDeletedWhileItsArchiveIsBuiltKeepsNoArchive checks that
// a PENDING version deleted while its archive job fetches the tree leaves
// no live archive once the job ends, and stays deleted.
func TestAccAVersionDeletedWhileItsArchiveIsBuiltKeepsNoArchive(t *testing.T) {
	h := newArchiveHarness(t, "network", fstest.MapFS{
		"network/main.tf": {Data: []byte("terraform {}\n")},
	}, DefaultSettings())
	v := h.release(t, "0.1.0")
	h.src.onTree = func() {
		if _, err := h.d.ver.Delete(t.Context(), by(h.acct, "alice"), h.module, v.ID); err != nil {
			t.Errorf("Delete = %v", err)
		}
	}
	r := h.archiveJob(t)
	if err := r.Handler(t.Context(), h.claim(t, r)); err != nil {
		t.Fatalf("the archive job = %v", err)
	}
	if live, err := h.objects.Live(t.Context(), objectstore.Modules, h.key(v.ID)); err != nil || live {
		t.Errorf("Live = %t, %v; want no live archive of a deleted version", live, err)
	}
	if _, err := h.d.ver.Version(t.Context(), h.acct, h.module, v.ID); !errors.Is(err, version.ErrNotFound) {
		t.Errorf("Version = %v, want ErrNotFound", err)
	}
}

func TestAccAModuleVersionFailsWhenItsArchiveCannotBeBuilt(t *testing.T) {
	big := bytes.Repeat([]byte("#"), 2048)
	small := Settings{Modules: ModuleSettings{MaxArchiveSize: 1024}}
	for name, c := range map[string]struct {
		files    fstest.MapFS
		settings Settings
		treeErr  error
		retried  bool
	}{
		"too large": {files: fstest.MapFS{"network/main.tf": {Data: big}}, settings: small},
		"no project root": {
			files: fstest.MapFS{"main.tf": {Data: []byte("terraform {}\n")}}, settings: DefaultSettings(),
		},
		"fetch keeps failing": {
			files: fstest.MapFS{"network/main.tf": {Data: []byte("terraform {}\n")}}, settings: DefaultSettings(),
			treeErr: errors.New("fetch: connection reset"), retried: true,
		},
		"link leaves the project root": {
			files: fstest.MapFS{
				"network/main.tf": {Data: []byte("terraform {}\n")},
				"network/readme":  {Data: []byte("../README.md"), Mode: fs.ModeSymlink | 0o777},
				"README.md":       {Data: []byte("# vpc\n")},
			},
			settings: DefaultSettings(),
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newArchiveHarness(t, "network", c.files, c.settings)
			h.src.treeErr = c.treeErr
			v := h.release(t, "0.1.0")
			r := h.archiveJob(t)
			job := h.claim(t, r)
			for c.retried && job.Attempt < job.MaxAttempts {
				if err := r.Handler(t.Context(), job); err == nil {
					t.Fatalf("attempt %d of a failing fetch succeeded", job.Attempt)
				}
				if got := h.state(t, v.ID).State; got != version.StatePending {
					t.Fatalf("after attempt %d of %d the version is %s, want PENDING", job.Attempt, job.MaxAttempts, got)
				}
				if _, err := h.q.FailAfter(t.Context(), job, errors.New("retry"), 0); err != nil {
					t.Fatal(err)
				}
				job = h.claim(t, r)
			}
			err := r.Handler(t.Context(), job)
			if c.retried != (err != nil) {
				t.Errorf("the last run of the archive job = %v", err)
			}
			if got := h.state(t, v.ID).State; got != version.StateFailed {
				t.Errorf("the version is %s, want FAILED", got)
			}
			if live, err := h.objects.Live(t.Context(), objectstore.Modules, h.key(v.ID)); err != nil || live {
				t.Errorf("Live = %t, %v; want no live archive", live, err)
			}
			listed, _, err := h.d.ver.Versions(t.Context(), h.acct, h.module, version.Page{Limit: 10})
			if err != nil || len(listed) != 0 {
				t.Errorf("Versions = %v, %v; want none without the failed", listed, err)
			}
			listed, _, err = h.d.ver.Versions(t.Context(), h.acct, h.module, version.Page{IncludeFailed: true, Limit: 10})
			if err != nil || len(listed) != 1 {
				t.Errorf("Versions with the failed = %v, %v; want the one", listed, err)
			}
			h.release(t, "0.1.0")
		})
	}
}
