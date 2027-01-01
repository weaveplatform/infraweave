package version_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/blobs"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/testcase"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// entry is one member of a test archive.
type entry struct {
	name, body string
	kind       byte
	size       int64
}

// targz is entries as a tar.gz. An entry whose size is set declares that
// many bytes, and the archive ends after its body.
func targz(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Typeflag: e.kind, Mode: 0o644, Size: int64(len(e.body))}
		if e.kind == tar.TypeSymlink {
			h.Linkname, h.Size = e.body, 0
		}
		if e.size > 0 {
			h.Size = e.size
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if e.kind == tar.TypeReg {
			if _, err := io.WriteString(tw, e.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// served answers every request with one response, or fails it with err.
type served struct {
	status int
	length int64
	body   []byte
	err    error
}

func (s *served) RoundTrip(r *http.Request) (*http.Response, error) {
	if s.err != nil {
		return nil, s.err
	}
	return &http.Response{
		StatusCode: s.status, ContentLength: s.length, Body: io.NopCloser(bytes.NewReader(s.body)), Request: r, Header: http.Header{},
	}, nil
}

// serve is a response of body with its length.
func serve(body []byte) *served {
	return &served{status: http.StatusOK, length: int64(len(body)), body: body}
}

// refusedAt reports a refusal of the request's field pointer whose detail
// names detail.
func refusedAt(pointer, detail string) func(error) bool {
	return func(err error) bool { return invalid(err, detail, pointer) }
}

// TestUnitPushVersionFailures checks that a push whose number, SHA or
// tarball does not hold is refused at the field at fault, that a tarball
// that cannot be fetched, unpacked or bounded is refused rather than
// released in part, and that a failing store or object store fails the
// push, with no archive committed.
func TestUnitPushVersionFailures(t *testing.T) {
	reg := byte(tar.TypeReg)
	good := targz(t, entry{name: "vpc-1/", kind: tar.TypeDir}, entry{name: "vpc-1/modules/", kind: tar.TypeDir},
		entry{name: "vpc-1/main.tf", body: "variable \"cidr\" {}\n", kind: reg})
	for _, tc := range []struct {
		name  string
		serve *served
		setup func(f *fixture, pv *registryapi.PushedVersion)
		want  func(error) bool
	}{
		{name: "it holds", serve: serve(good), want: is(nil)},
		{
			name: "the number is none", serve: serve(good),
			setup: func(_ *fixture, pv *registryapi.PushedVersion) { pv.Number = "x" }, want: refusedAt("/version", ""),
		},
		{
			name: "the SHA is short", serve: serve(good),
			setup: func(_ *fixture, pv *registryapi.PushedVersion) { pv.CommitSHA = "abc" }, want: refusedAt("/commitSha", ""),
		},
		{
			name: "the URL is not https", serve: serve(good),
			setup: func(_ *fixture, pv *registryapi.PushedVersion) { pv.TarballURL = "http://x.test/a" }, want: refusedAt("/tarballURL", ""),
		},
		{
			name: "the module is unread", serve: serve(good),
			setup: func(f *fixture, _ *registryapi.PushedVersion) { f.modules.err = errBoom }, want: is(errBoom),
		},
		{
			name: "the held numbers are unread", serve: serve(good),
			setup: func(f *fixture, _ *registryapi.PushedVersion) { f.store.errs["HeldVersions"] = errBoom }, want: is(errBoom),
		},
		{name: "nothing fetches", want: is(kernel.ErrUnavailable)},
		{name: "the host does not answer", serve: &served{err: errBoom}, want: refusedAt("/tarballURL", "boom")},
		{name: "the host answers 404", serve: &served{status: 404}, want: refusedAt("/tarballURL", "answered 404")},
		{name: "the length is unknown", serve: &served{status: 200, length: -1}, want: refusedAt("/tarballURL", "Content-Length")},
		{name: "the tarball is too large", serve: &served{status: 200, length: 1 << 30}, want: refusedAt("/tarballURL", "exceeds")},
		{name: "it is not gzipped", serve: serve([]byte("plain")), want: refusedAt("/tarballURL", "not gzipped")},
		{name: "it is not a tarball", serve: serve(gzipped(t, strings.Repeat("x", 1024))), want: refusedAt("/tarballURL", "not a tarball")},
		{name: "it is empty", serve: serve(targz(t, entry{name: "./", kind: tar.TypeDir})), want: refusedAt("/tarballURL", "")},
		{
			name:  "it has two top directories",
			serve: serve(targz(t, entry{name: "a/main.tf", kind: reg}, entry{name: "b/main.tf", kind: reg})), want: refusedAt("/tarballURL", ""),
		},
		{name: "its directory holds no file", serve: serve(targz(t, entry{name: "a/", kind: tar.TypeDir})), want: refusedAt("/tarballURL", "")},
		{
			name:  "a link leaves the module",
			serve: serve(targz(t, entry{name: "a/main.tf", kind: reg}, entry{name: "a/x/out", body: "../../../etc", kind: tar.TypeSymlink})),
			want:  refusedAt("/tarballURL", ""),
		},
		{
			name:  "a file is named twice",
			serve: serve(targz(t, entry{name: "a/main.tf", kind: reg}, entry{name: "a/main.tf", kind: reg})), want: refusedAt("/tarballURL", ""),
		},
		{
			name:  "a file is under a file",
			serve: serve(targz(t, entry{name: "a/x", kind: reg}, entry{name: "a/x/main.tf", kind: reg})), want: refusedAt("/tarballURL", ""),
		},
		{
			name:  "its files outgrow the archive",
			serve: serve(targz(t, entry{name: "a/main.tf", kind: reg, size: 1 << 21})), want: refusedAt("/tarballURL", "exceed"),
		},
		{
			name:  "it is cut short",
			serve: serve(targz(t, entry{name: "a/main.tf", body: "x", kind: reg, size: 100})), want: refusedAt("/tarballURL", ""),
		},
		{
			name: "the archive is not stored", serve: serve(good),
			setup: func(f *fixture, _ *registryapi.PushedVersion) { f.objects.errs["Put"] = errBoom }, want: is(errBoom),
		},
		{
			name: "the version is not written", serve: serve(good),
			setup: func(f *fixture, _ *registryapi.PushedVersion) { f.store.errs["CreateVersion"] = errBoom }, want: is(errBoom),
		},
		{
			name: "the archive is not recorded", serve: serve(good),
			setup: func(f *fixture, _ *registryapi.PushedVersion) { f.store.errs["SetArchive"] = errBoom }, want: is(errBoom),
		},
		{
			name: "the archive is not committed", serve: serve(good),
			setup: func(f *fixture, _ *registryapi.PushedVersion) { f.objects.errs["Commit"] = errBoom }, want: is(errBoom),
		},
		{
			name: "the metadata is not written", serve: serve(good),
			setup: func(f *fixture, _ *registryapi.PushedVersion) { f.store.errs["SetMetadata"] = errBoom }, want: is(errBoom),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			pv := registryapi.PushedVersion{
				Account: f.store.v.Account, Module: f.store.v.Module, Number: "1.0.0",
				CommitSHA: strings.Repeat("a", 40), TarballURL: "https://x.test/vpc.tar.gz", By: by(f.store.v.Account, "ci"),
			}
			if tc.setup != nil {
				tc.setup(f, &pv)
			}
			d := version.Deps{Store: f.store, Outcomes: f.store, Modules: f.modules, DB: db{}, MaxArchive: 1 << 20, Objects: f.objects, Jobs: f.jobs}
			if tc.serve != nil {
				d.Fetch = &http.Client{Transport: tc.serve}
			}
			_, err := version.New(d).PushVersion(t.Context(), pv)
			if !tc.want(err) {
				t.Errorf("PushVersion = %v", err)
			}
			if active := len(f.store.states) == 1; active != (err == nil) {
				t.Errorf("the push answered %v and set the states %v", err, f.store.states)
			}
		})
	}
}

func gzipped(t *testing.T, s string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := io.WriteString(zw, s); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// uploads holds one uploaded local workspace.
type uploads struct {
	body                       []byte
	live                       bool
	liveErr, commitErr, opened error
}

func (u *uploads) Live(context.Context, objectstore.Name, string) (bool, error) {
	return u.live, u.liveErr
}

func (u *uploads) CommitUpload(context.Context, objectstore.Name, string) (objectstore.Object, error) {
	return objectstore.Object{}, u.commitErr
}

func (u *uploads) Open(context.Context, objectstore.Name, string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(u.body)), u.opened
}

// TestUnitProposeWorkspaceFailures checks that a proposal whose upload is
// missing, short or no archive is refused at the workspace, that a
// configuration file that does not hold refuses it, and that each failing
// dependency fails it, with no run started.
func TestUnitProposeWorkspaceFailures(t *testing.T) {
	reg := byte(tar.TypeReg)
	config := func(body string) []byte {
		return targz(t, entry{name: "main.tf", kind: reg}, entry{name: runsapi.RuntimeFilePath, body: body, kind: reg})
	}
	const tests = "tests:\n  - name: a\n    id: a\n  - name: b\n    id: b\n    depends_on: [a]\n"
	for _, tc := range []struct {
		name  string
		setup func(f *fixture, u *uploads)
		bound func(d *version.Deps)
		want  func(error) bool
	}{
		{name: "it holds", want: is(nil)},
		{name: "the module is unread", setup: func(f *fixture, _ *uploads) { f.modules.err = errBoom }, want: is(errBoom)},
		{name: "local preview is off", setup: func(f *fixture, _ *uploads) { f.modules.m.LocalPreview = false }, want: is(registryapi.ErrLocalPreview)},
		{name: "the module is disabled", setup: func(f *fixture, _ *uploads) { f.modules.m.Disabled = true }, want: is(registryapi.ErrModuleDisabled)},
		{name: "nothing holds uploads", bound: func(d *version.Deps) { d.Uploads = nil }, want: is(kernel.ErrUnavailable)},
		{name: "the head is unread", setup: func(f *fixture, _ *uploads) { f.sources.resolveErr = errBoom }, want: is(errBoom)},
		{name: "the upload is unread", setup: func(_ *fixture, u *uploads) { u.liveErr = errBoom }, want: is(errBoom)},
		{
			name: "the upload was never put", setup: func(_ *fixture, u *uploads) { u.commitErr = blobs.ErrNotUploaded },
			want: refusedAt("/workspace", "No uploaded local workspace"),
		},
		{
			name: "the upload is not the size it declared", setup: func(_ *fixture, u *uploads) { u.commitErr = objectstore.ErrSize },
			want: refusedAt("/workspace", "other bytes"),
		},
		{name: "the upload is not committed", setup: func(_ *fixture, u *uploads) { u.commitErr = errBoom }, want: is(errBoom)},
		{name: "the upload does not open", setup: func(_ *fixture, u *uploads) { u.opened = errBoom }, want: is(errBoom)},
		{name: "it is not gzipped", setup: func(_ *fixture, u *uploads) { u.body = []byte("x") }, want: refusedAt("/workspace", "not a tar.gz")},
		{
			name: "it is not a tar", setup: func(_ *fixture, u *uploads) { u.body = gzipped(t, strings.Repeat("x", 1024)) },
			want: refusedAt("/workspace", "not a tar.gz"),
		},
		{
			name: "its configuration is too large", setup: func(_ *fixture, u *uploads) {
				u.body = targz(t, entry{name: runsapi.RuntimeFilePath, kind: reg, size: runsapi.SourceFileLimit + 1})
			}, want: is(runsapi.ErrFileTooLarge),
		},
		{
			name: "its configuration is cut short", setup: func(_ *fixture, u *uploads) {
				u.body = targz(t, entry{name: runsapi.RuntimeFilePath, body: "x", kind: reg, size: 100})
			}, want: is(io.ErrUnexpectedEOF),
		},
		{name: "its configuration does not parse", setup: func(_ *fixture, u *uploads) { u.body = config("tests: 3\n") }, want: refusedAt("", "must be a list")},
		{name: "a case's settings do not hold", setup: func(f *fixture, _ *uploads) { f.runtime.err = errBoom }, want: func(err error) bool { return err != nil }},
		{name: "the workspace is not written", setup: func(f *fixture, _ *uploads) { f.store.errs["AddWorkspace"] = errBoom }, want: is(errBoom)},
		{name: "the run is not created", setup: func(f *fixture, _ *uploads) { f.creator.err = errBoom }, want: is(errBoom)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.modules.m.LocalPreview = true
			u := &uploads{body: config(tests)}
			if tc.setup != nil {
				tc.setup(f, u)
			}
			d := version.Deps{Store: f.store, Outcomes: f.store, Modules: f.modules, DB: db{}, Uploads: u}
			if tc.bound != nil {
				tc.bound(&d)
			}
			svc := version.New(d)
			svc.BindSources(f.sources)
			svc.BindTestRuns(version.TestRunDeps{
				Creator: f.creator, Runtime: f.runtime,
				Elements: func(context.Context, kernel.AccountID, kernel.ULID) ([]runsapi.ConfigElement, error) { return nil, nil },
			})
			runs, err := svc.ProposeWorkspace(t.Context(), by(f.modules.m.Account, "alice"), f.modules.m.ID, kernel.NewULID().String(), nil, "alice")
			if !tc.want(err) {
				t.Errorf("ProposeWorkspace = %v", err)
			}
			if want := map[bool]int{true: 1, false: 0}[err == nil]; len(runs) != want {
				t.Errorf("the proposal answered %v and started %d runs, want %d: b waits on a", err, len(runs), want)
			}
		})
	}
	t.Run("nothing reads sources or creates runs", func(t *testing.T) {
		f := newFixture(t)
		f.modules.m.LocalPreview = true
		svc := version.New(version.Deps{Store: f.store, Outcomes: f.store, Modules: f.modules, DB: db{}, Uploads: &uploads{body: config(tests)}})
		propose := func(upload string) error {
			_, err := svc.ProposeWorkspace(t.Context(), by(f.modules.m.Account, "alice"), f.modules.m.ID, upload, nil, "alice")
			return err
		}
		if err := propose("nonsense"); !invalid(err, "No uploaded local workspace", "/workspace") {
			t.Errorf("a proposal of no upload = %v", err)
		}
		if err := propose(kernel.NewULID().String()); !is(kernel.ErrUnavailable)(err) {
			t.Errorf("a proposal with no sources = %v, want unavailable", err)
		}
		svc.BindSources(f.sources)
		if err := propose(kernel.NewULID().String()); !is(kernel.ErrUnavailable)(err) {
			t.Errorf("a proposal with no runs domain = %v, want unavailable", err)
		}
	})
}

// TestUnitPushedFailures checks that a push whose module, tracked commit
// or source cannot be read or written fails, so the delivery is retried,
// and releases nothing.
func TestUnitPushedFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(f *fixture)
		want  error
	}{
		"the module is unread":              {func(f *fixture) { f.modules.err = errBoom }, errBoom},
		"the tracked commit is not written": {func(f *fixture) { f.modules.trackedErr = errBoom }, errBoom},
		"no source is bound":                {func(f *fixture) { f.svc = f.service(true, false, true) }, kernel.ErrUnavailable},
		"the commit is unread":              {func(f *fixture) { f.sources.resolveErr = errBoom }, errBoom},
		"the version is not written":        {func(f *fixture) { f.store.errs["CreateVersion"] = errBoom }, errBoom},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			tc.setup(f)
			err := f.svc.Pushed(t.Context(), registryapi.Push{
				Account: f.store.v.Account, Module: f.store.v.Module, Branch: "main", Commit: "head", Outcome: registryapi.PushTrack,
			})
			if !is(tc.want)(err) || len(f.store.created) != 0 {
				t.Errorf("Pushed = %v, released %d versions; want %v and none", err, len(f.store.created), tc.want)
			}
		})
	}
}

// TestUnitParseRunFailures checks that a release whose PARSE run cannot
// be created writes no version, and that each failing read or write of a
// PARSE run's end fails it, leaving the version PENDING.
func TestUnitParseRunFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(f *fixture)
		want  error
	}{
		"nothing creates runs":   {func(f *fixture) { f.svc = f.service(true, true, false) }, kernel.ErrUnavailable},
		"the run is not created": {func(f *fixture) { f.creator.err = errBoom }, errBoom},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			image := "registry.example/runner:1"
			f.modules.m.RunnerImage = &image
			tc.setup(f)
			_, err := f.svc.CreateVersion(t.Context(), registryapi.NewVersion{Account: f.store.v.Account, Module: f.store.v.Module, Number: "1.0.0"})
			if !is(tc.want)(err) || len(f.store.created) != 0 {
				t.Errorf("CreateVersion = %v, released %d versions; want %v and none", err, len(f.store.created), tc.want)
			}
		})
	}
	for name, tc := range map[string]struct {
		setup    func(f *fixture)
		state    kernel.RunState
		metadata string
		want     func(error) bool
	}{
		"no version names the run":    {func(f *fixture) { f.store.errs["LockParsedVersion"] = version.ErrNotFound }, kernel.RunStateFinished, "{}", is(nil)},
		"the version is unread":       {func(f *fixture) { f.store.errs["LockParsedVersion"] = errBoom }, kernel.RunStateFinished, "{}", is(errBoom)},
		"the failure is not written":  {func(f *fixture) { f.store.errs["SetParseFailed"] = errBoom }, kernel.RunStateFailed, "", is(errBoom)},
		"the metadata does not parse": {func(*fixture) {}, kernel.RunStateFinished, "[", func(err error) bool { return err != nil }},
		"the metadata is not written": {func(f *fixture) { f.store.errs["SetMetadata"] = errBoom }, kernel.RunStateFinished, "{}", is(errBoom)},
		"the test runs are unread": {func(f *fixture) {
			f.store.v.ArchiveKey, f.store.v.TestCount = "k", 1
			f.store.errs["TestRuns"] = errBoom
		}, kernel.RunStateFinished, "{}", is(errBoom)},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			run := kernel.NewULID()
			f.store.v.ParseRun = &run
			tc.setup(f)
			err := f.svc.ParseEnded(t.Context(), runsapi.ParseEnded{
				Account: f.store.v.Account, Module: f.store.v.Module, Run: run, State: tc.state, Metadata: json.RawMessage(tc.metadata),
			})
			if !tc.want(err) || len(f.store.states) != 0 {
				t.Errorf("ParseEnded = %v, states %v; want no state set", err, f.store.states)
			}
		})
	}
}

// TestUnitWorkspaceTestRunEnded checks that the end of a proposed local
// workspace's test run changes no version, and that each failing read or
// write fails it.
func TestUnitWorkspaceTestRunEnded(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(f *fixture)
		want  error
	}{
		"it passes":                  {func(*fixture) {}, nil},
		"the workspace is gone":      {func(f *fixture) { f.store.errs["LockWorkspace"] = version.ErrNotFound }, nil},
		"the workspace is unread":    {func(f *fixture) { f.store.errs["LockWorkspace"] = errBoom }, errBoom},
		"the outcome is not written": {func(f *fixture) { f.store.errs["SetTestPassed"] = errBoom }, errBoom},
		"the end was heard before":   {func(f *fixture) { f.store.recorded = false }, nil},
		"the runs are unread":        {func(f *fixture) { f.store.errs["WorkspaceTestRuns"] = errBoom }, errBoom},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.store.run = version.TestRun{Module: f.store.v.Module, Workspace: kernel.NewULID(), Run: kernel.NewULID(), ID: "a"}
			f.store.cases = []testcase.Case{{Name: "a", ID: "a"}}
			tc.setup(f)
			err := f.svc.Ended(t.Context(), runsapi.TestEnded{
				Account: f.store.v.Account, Module: f.store.v.Module, Run: f.store.run.Run, State: kernel.RunStateFinished, Destroyed: true,
			})
			if !is(tc.want)(err) || len(f.store.states) != 0 {
				t.Errorf("Ended = %v, states %v; want %v and no version changed", err, f.store.states, tc.want)
			}
		})
	}
}

// TestUnitPushedTarballStaysInItsDirectory checks that no entry of a
// pushed tarball is written or read through a link that leaves the
// tarball's directory: a file named under such a link is written nowhere,
// and a README that reaches outside through links that each look
// contained is not read into the version's metadata.
func TestUnitPushedTarballStaysInItsDirectory(t *testing.T) {
	push := func(t *testing.T, tarball []byte) (*fixture, error) {
		t.Helper()
		f := newFixture(t)
		_, err := version.New(version.Deps{
			Store: f.store, Outcomes: f.store, Modules: f.modules, DB: db{}, MaxArchive: 1 << 20, Objects: f.objects, Jobs: f.jobs,
			Fetch: &http.Client{Transport: serve(tarball)},
		}).PushVersion(t.Context(), registryapi.PushedVersion{
			Account: f.store.v.Account, Module: f.store.v.Module, Number: "1.0.0",
			CommitSHA: strings.Repeat("a", 40), TarballURL: "https://x.test/vpc.tar.gz", By: by(f.store.v.Account, "ci"),
		})
		return f, err
	}
	reg := byte(tar.TypeReg)
	t.Run("a file under a link out", func(t *testing.T) {
		outside := t.TempDir()
		_, err := push(t, targz(t, entry{name: "a/main.tf", kind: reg}, entry{name: "a/x", body: outside, kind: tar.TypeSymlink},
			entry{name: "a/x/planted", body: "planted", kind: reg}))
		if !invalid(err, "", "/tarballURL") {
			t.Errorf("PushVersion = %v, want the tarball refused", err)
		}
		if _, err := os.Stat(filepath.Join(outside, "planted")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("the tarball wrote outside its directory: %v", err)
		}
	})
	t.Run("a README through links out", func(t *testing.T) {
		tmp := t.TempDir()
		t.Setenv("TMPDIR", tmp)
		t.Setenv("TMP", tmp)
		if err := os.WriteFile(filepath.Join(tmp, "secret"), []byte("the server's own"), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := push(t, targz(t, entry{name: "a/main.tf", kind: reg}, entry{name: "a/d/up", body: "..", kind: tar.TypeSymlink},
			entry{name: "a/README.md", body: "d/up/../secret", kind: tar.TypeSymlink}))
		if err != nil {
			t.Fatalf("PushVersion = %v", err)
		}
		if got := f.store.metadata.Root.Readme; got != "" {
			t.Errorf("the metadata's readme is %q, read from outside the tarball", got)
		}
	})
}
