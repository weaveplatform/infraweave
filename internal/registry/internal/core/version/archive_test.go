package version_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/internal/kernel"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/testcase"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// TestUnitArchiveJob checks the archive job's outcome for each failure:
// a job it cannot read is dropped, a version gone or no longer PENDING
// is left, a failure no retry mends makes the version FAILED at once,
// another fails it only on the job's last attempt, and a failure in the
// job's transaction is the job's error.
func TestUnitArchiveJob(t *testing.T) {
	const last = 3
	for _, tc := range []struct {
		name      string
		attempt   int
		setup     func(f *fixture)
		want      func(error) bool
		states    []version.State
		completed int
	}{
		{name: "the version is gone", setup: func(f *fixture) { f.store.errs["Version"] = version.ErrNotFound }, want: is(nil)},
		{name: "the version is unread", setup: func(f *fixture) { f.store.errs["Version"] = errBoom }, want: is(errBoom)},
		{name: "the version is ACTIVE", setup: func(f *fixture) { f.store.v.State = version.StateActive }, want: is(nil)},
		{name: "the version is archived", setup: func(f *fixture) { f.store.v.ArchiveKey = "k" }, want: is(nil)},
		{name: "the module is unread", setup: func(f *fixture) { f.modules.err = errBoom }, want: is(errBoom)},
		{
			name: "the module is unread on the last attempt", attempt: last, setup: func(f *fixture) { f.modules.err = errBoom },
			want: is(errBoom), states: []version.State{version.StateFailed},
		},
		{name: "the failure is not recorded on the last attempt", attempt: last, setup: func(f *fixture) {
			f.modules.err = errBoom
			f.jobs.errs["HoldTx"] = errors.New("held elsewhere")
		}, want: func(err error) bool { return err != nil && !errors.Is(err, errBoom) }},
		{name: "no source is bound", setup: func(f *fixture) { f.svc = f.service(true, false, true) }, want: is(kernel.ErrUnavailable)},
		{name: "the tree is unfetched", setup: func(f *fixture) { f.sources.treeErr = errBoom }, want: is(errBoom)},
		{
			name: "the tree is too large", setup: func(f *fixture) { f.sources.treeErr = registryapi.ErrTooLarge },
			want: is(nil), states: []version.State{version.StateFailed}, completed: 1,
		},
		{name: "the failure is not written", setup: func(f *fixture) {
			f.sources.treeErr = registryapi.ErrRefNotFound
			f.store.errs["SetVersionState"] = errBoom
		}, want: is(errBoom)},
		{
			name: "the tree has no file", setup: func(f *fixture) { f.sources.tree = fstest.MapFS{"empty": {Mode: fs.ModeDir}} },
			want: is(nil), states: []version.State{version.StateFailed}, completed: 1,
		},
		{name: "a link leaves the tree", setup: func(f *fixture) {
			f.sources.tree["out"] = &fstest.MapFile{Data: []byte("../../etc"), Mode: fs.ModeSymlink}
		}, want: is(nil), states: []version.State{version.StateFailed}, completed: 1},
		{name: "an absolute link", setup: func(f *fixture) {
			f.sources.tree["out"] = &fstest.MapFile{Data: []byte("/etc"), Mode: fs.ModeSymlink}
		}, want: is(nil), states: []version.State{version.StateFailed}, completed: 1},
		{name: "the archive is too large", setup: func(f *fixture) {
			f.svc = version.New(version.Deps{Store: f.store, Outcomes: f.store, Modules: f.modules, DB: db{}, Objects: f.objects, Jobs: f.jobs, MaxArchive: 8})
			f.svc.BindSources(f.sources)
		}, want: is(nil), states: []version.State{version.StateFailed}, completed: 1},
		{name: "the archive is not stored", setup: func(f *fixture) { f.objects.errs["Put"] = errBoom }, want: is(errBoom)},
		{name: "the job is not held", setup: func(f *fixture) { f.jobs.errs["HoldTx"] = errBoom }, want: is(errBoom)},
		{
			name: "the version is deleted while it is built", setup: func(f *fixture) { f.store.errs["SetArchive"] = version.ErrNotFound },
			want: is(nil), completed: 1,
		},
		{name: "the archive is not recorded", setup: func(f *fixture) { f.store.errs["SetArchive"] = errBoom }, want: is(errBoom)},
		{name: "the archive is not committed", setup: func(f *fixture) { f.objects.errs["Commit"] = errBoom }, want: is(errBoom)},
		{name: "the metadata is not written", setup: func(f *fixture) { f.store.errs["SetMetadata"] = errBoom }, want: is(errBoom)},
		{name: "the test cases are unread", setup: func(f *fixture) { f.store.errs["TestCases"] = errBoom }, want: is(errBoom)},
		{
			name: "the version becomes ACTIVE", setup: func(*fixture) {}, want: is(nil),
			states: []version.State{version.StateActive}, completed: 1,
		},
		{
			name: "the job is not completed", setup: func(f *fixture) { f.jobs.errs["CompleteTx"] = errBoom }, want: is(errBoom),
			states: []version.State{version.StateActive},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			tc.setup(f)
			attempt := tc.attempt
			if attempt == 0 {
				attempt = 1
			}
			if err := f.svc.Archive(t.Context(), f.job(t, attempt)); !tc.want(err) {
				t.Fatalf("Archive = %v", err)
			}
			if !slices.Equal(f.store.states, tc.states) || f.jobs.completed != tc.completed {
				t.Errorf("states %v and %d completed, want %v and %d", f.store.states, f.jobs.completed, tc.states, tc.completed)
			}
		})
	}
	t.Run("a job it cannot read", func(t *testing.T) {
		f := newFixture(t)
		job := f.job(t, 1)
		job.Payload = []byte("{")
		if err := f.svc.Archive(t.Context(), job); err == nil || f.objects.put != nil {
			t.Errorf("Archive = %v, put %d bytes", err, len(f.objects.put))
		}
	})
}

// TestUnitArchiveContents checks the archive's entries: files and links
// within the tree at its root, sorted, executable files 0755 and others
// 0644, every entry at one time, and the metadata of the same tree.
func TestUnitArchiveContents(t *testing.T) {
	f := newFixture(t)
	f.modules.m.ProjectRoot = new("infra")
	f.sources.tree = fstest.MapFS{
		"main.tf":         {Data: []byte("variable \"cidr\" {}\n")},
		"bin/run.sh":      {Data: []byte("#!/bin/sh\n"), Mode: 0o755},
		"modules/a/a.tf":  {Data: []byte("")},
		"modules/a/alias": {Data: []byte("a.tf"), Mode: fs.ModeSymlink},
		"pipe":            {Mode: fs.ModeNamedPipe},
	}
	if err := f.svc.Archive(t.Context(), f.job(t, 1)); err != nil {
		t.Fatal(err)
	}
	gz, err := gzip.NewReader(bytes.NewReader(f.objects.put))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for r := tar.NewReader(gz); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
		if h.ModTime.Unix() != 0 || h.Uid != 0 {
			t.Errorf("%s at %v owned by %d", h.Name, h.ModTime, h.Uid)
		}
		got = append(got, h.Name+" "+fs.FileMode(h.Mode).String()+" "+h.Linkname)
	}
	want := []string{"bin/run.sh -rwxr-xr-x ", "main.tf -rw-r--r-- ", "modules/a/a.tf -rw-r--r-- ", "modules/a/alias -rwxrwxrwx a.tf"}
	if !slices.Equal(got, want) {
		t.Errorf("entries %q, want %q", got, want)
	}
	if f.store.metadata == nil || len(f.store.metadata.Root.Inputs) != 1 || len(f.store.metadata.Submodules) != 1 {
		t.Errorf("metadata %+v", f.store.metadata)
	}
	if len(f.objects.committed) != 1 || f.objects.committed[0] != f.store.archive {
		t.Errorf("committed %v, recorded %q", f.objects.committed, f.store.archive)
	}
}

// TestUnitArchiveStartsTestRuns checks that an archived version with test
// cases stays PENDING and starts the run of each case that waits for no
// other, carrying the module's elements under the case's variables, and
// that a run that cannot be created or recorded fails the job.
func TestUnitArchiveStartsTestRuns(t *testing.T) {
	cases := []testcase.Case{
		{Name: "first", ID: "a", Negative: true},
		{Name: "second", DependsOn: []string{"a"}},
	}
	t.Run("the ready case starts", func(t *testing.T) {
		f := newFixture(t)
		f.store.cases = cases
		f.modules.m.ProjectRoot, f.modules.m.RunnerImage = new("infra"), new("runner:1")
		f.runtime.env = variables("REGION", "west")
		f.elements = []runsapi.ConfigElement{
			{Name: "REGION", Value: []byte("east")},
			{Name: "TOKEN", Value: []byte("t")},
			{Name: "REGION", FileMount: true, Value: []byte("f")},
		}
		if err := f.svc.Archive(t.Context(), f.job(t, 1)); err != nil {
			t.Fatal(err)
		}
		if len(f.store.states) != 0 || len(f.creator.reqs) != 1 || len(f.store.runs) != 1 {
			t.Fatalf("states %v, %d runs created, %d recorded", f.store.states, len(f.creator.reqs), len(f.store.runs))
		}
		r := f.creator.reqs[0]
		names := make([]string, 0, len(r.ConfigElements))
		for _, e := range r.ConfigElements {
			names = append(names, e.Name+"="+string(e.Value))
		}
		if r.Title != "first" || r.Type != kernel.RunTypeTesting || r.TriggeredBy != "registry" || !*r.ExpectFailure ||
			r.Module.ProjectRoot != "infra" || r.Module.RunnerImage != "runner:1" || r.SkipNote != "" ||
			!slices.Equal(names, []string{"TOKEN=t", "REGION=f", "REGION=west"}) {
			t.Errorf("created %+v with elements %v", r, names)
		}
		if got := f.store.runs[0]; got.Run != f.creator.ids[0] || got.ID != "a" || got.Index != 0 || !got.Negative {
			t.Errorf("recorded %+v", got)
		}
	})
	for _, tc := range []struct {
		name  string
		setup func(f *fixture)
		want  error
	}{
		{"no runs domain is bound", func(f *fixture) { f.svc = f.service(true, true, false) }, kernel.ErrUnavailable},
		{"the module is unread", func(f *fixture) { f.modules.err, f.modules.ok = errBoom, 1 }, errBoom},
		{"the elements are unread", func(f *fixture) { f.elementsErr = errBoom }, errBoom},
		{"the settings are refused", func(f *fixture) { f.runtime.err = errBoom }, errBoom},
		{"the run is not created", func(f *fixture) { f.creator.err = errBoom }, errBoom},
		{"the run is not recorded", func(f *fixture) { f.store.errs["AddTestRun"] = errBoom }, errBoom},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.store.cases = cases
			tc.setup(f)
			if err := f.svc.Archive(t.Context(), f.job(t, 1)); !errors.Is(err, tc.want) {
				t.Errorf("Archive = %v, want %v", err, tc.want)
			}
		})
	}
}
