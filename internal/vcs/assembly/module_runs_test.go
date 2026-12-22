package assembly

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/blobs"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/fs"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/tx"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/integration"
	"github.com/weaveplatform/infraweave/internal/vcs/internal/core/port"
)

// sourceObjects gives the domain w starts a blob lifecycle over a
// directory, and answers it.
func (w *world) sourceObjects() *blobs.Objects {
	w.t.Helper()
	bucket, err := fs.New(objectstore.FSConfig{Root: w.t.TempDir()}, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	w.t.Cleanup(func() { _ = bucket.Close() })
	store, err := objectstore.New(objectstore.Defaults(), func(string) (objectstore.Bucket, error) { return bucket, nil })
	if err != nil {
		w.t.Fatal(err)
	}
	o := blobs.New(w.db, queue.New(w.db), store, w.keys, objectstore.Defaults())
	w.objects = o
	return o
}

// source asks sources for run's source of module at req in a
// transaction, as a run's handover does.
func (w *world) source(sources runsapi.ModuleRunSources, module, run kernel.ULID, req runsapi.SourceRequest) (runsapi.Source, error) {
	var got runsapi.Source
	err := tx.Do(w.t.Context(), w.db, tx.Options{}, func(ctx context.Context) error {
		var err error
		got, err = sources.Source(ctx, w.acct, module, run, req)
		return err
	})
	return got, err
}

// entries opens key of the sources store and answers its tar's regular
// files by name.
func entries(t *testing.T, o *blobs.Objects, key string) map[string]string {
	t.Helper()
	r, err := o.Open(t.Context(), objectstore.Sources, key)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close() //nolint:errcheck // read in full
	zr, err := gzip.NewReader(r)
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(zr)
	out := map[string]string{}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			b, err := io.ReadAll(tr)
			if err != nil {
				t.Fatal(err)
			}
			out[h.Name] = string(b)
		}
	}
}

// TestAccModuleRunSource checks a module run's source: an archive of the
// commit the server fetched with the integration's own credential,
// holding the sparse paths and a .git that names no remote and no
// credential, the module's project root as the checkout's root, kept
// live under the account and the run and built once; raw Git fetched
// with no credential; an archive over the request's bound refused; a
// detached module refused; the run's release deleting its archive; and a
// token row naming both a stack and a module, or neither, refused.
//
// ref: decision 0012 § "Source access for runs"
func TestAccModuleRunSource(t *testing.T) {
	w := newWorld(t)
	h := newTreeHost(t)
	w.cas = append(w.cas, h.ca())
	commit := h.repo.Commit("main", "first", map[string]string{
		"modules/net/main.tf": "# net\n", "docs/README.md": "# docs\n",
	})
	gitlab, raw, detached := kernel.NewULID(), kernel.NewULID(), kernel.NewULID()
	w.modules = moduleBook{sources: map[kernel.ULID]registryapi.ModuleSource{
		gitlab: {
			Provider: integration.GitLab, Namespace: "acme", Repository: "terraform-aws-vpc",
			Branch: "main", ProjectRoot: "modules/net", Space: w.acct.ULID,
		},
		raw: {
			Provider: integration.Git, Repository: "terraform-aws-vpc", Branch: "main",
			URL: h.srv.URL + "/raw/terraform-aws-vpc.git", Space: w.acct.ULID,
		},
		detached: {
			Provider: integration.GitLab, Namespace: "acme", Repository: "terraform-aws-vpc",
			Branch: "main", Space: w.acct.ULID, Detached: true,
		},
	}}
	w.keepDefault(integration.GitLab, port.Settings{APIHost: h.srv.URL}, h.token)
	objects := w.sourceObjects()
	w.start("")
	sources := w.domain.ModuleRunSources()
	req := runsapi.SourceRequest{Commit: commit, SparsePaths: []string{"modules"}, MaxSize: 1 << 20}

	run := kernel.NewULID()
	before := len(h.auth.all())
	got, err := w.source(sources, gitlab, run, req)
	key := w.acct.String() + "/" + run.String()
	if err != nil || got.Archive != key || got.Root != "modules/net" {
		t.Fatalf("the GitLab module's run source = %+v, %v", got, err)
	}
	files := entries(t, objects, key)
	if files["modules/net/main.tf"] != "# net\n" || strings.TrimSpace(files[".git/HEAD"]) != commit ||
		strings.Contains(files[".git/config"], "[remote") {
		t.Errorf("the archive holds %v", slices.Sorted(maps.Keys(files)))
	}
	if _, ok := files["docs/README.md"]; ok {
		t.Error("the archive holds a path outside the sparse paths")
	}
	for name, body := range files {
		if strings.Contains(body, h.token) {
			t.Errorf("the archive's %s names the integration's token", name)
		}
	}
	fetched := h.auth.all()[before:]
	if len(fetched) == 0 {
		t.Error("the GitLab fetch sent no request")
	}
	for _, c := range fetched {
		if c == "" {
			t.Error("the GitLab fetch sent no credential")
		}
	}
	if _, err := w.source(sources, gitlab, run, req); err != nil || len(h.auth.all()) != before+len(fetched) {
		t.Errorf("a second source = %v after %d more fetches", err, len(h.auth.all())-before-len(fetched))
	}

	w.release(run)
	if live, err := objects.Live(t.Context(), objectstore.Sources, key); err != nil || live {
		t.Errorf("the released run's archive is live %v, %v", live, err)
	}

	before = len(h.auth.all())
	rawRun := kernel.NewULID()
	if got, err := w.source(sources, raw, rawRun, req); err != nil || got.Root != "" ||
		entries(t, objects, w.acct.String()+"/"+rawRun.String())["modules/net/main.tf"] != "# net\n" {
		t.Errorf("the raw Git module's run source = %+v, %v", got, err)
	}
	for _, c := range h.auth.all()[before:] {
		if c != "" {
			t.Errorf("the raw Git fetch sent the credential %q", c)
		}
	}

	small := req
	small.MaxSize = 8
	if _, err := w.source(sources, gitlab, kernel.NewULID(), small); !errors.Is(err, runsapi.ErrSourceTooLarge) {
		t.Errorf("a source over its bound = %v, want ErrSourceTooLarge", err)
	}
	if _, err := w.source(sources, detached, kernel.NewULID(), req); err == nil {
		t.Error("a detached module's run source succeeded")
	} else if _, ok := errors.AsType[*kernel.Invalid](err); !ok {
		t.Errorf("a detached module's run source = %v, want a *kernel.Invalid", err)
	}

	for name, owners := range map[string][2]any{
		"both": {kernel.NewULID(), kernel.NewULID()}, "neither": {nil, nil},
	} {
		_, err := w.db.Exec(t.Context(), `INSERT INTO vcs_run_tokens (account_id, run_id, token_id,
			stack_id, module_id, integration_id, provider, namespace, repository, expires_at)
			VALUES ($1, $2, 't', $3, $4, $2, 'GITLAB', 'acme', 'infra', now())`,
			w.acct, kernel.NewULID(), owners[0], owners[1])
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); !ok || pgErr.Code != "23514" {
			t.Errorf("a run token naming %s a stack and a module = %v, want a check violation", name, err)
		}
	}
	if strings.Contains(w.logged.String(), h.token) {
		t.Error("the log names the integration's token")
	}
}
