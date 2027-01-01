package version_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/version"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
)

// invalid reports a *kernel.Invalid whose detail holds detail and, when
// pointer is set, whose field error points at it.
func invalid(err error, detail, pointer string) bool {
	inv, ok := errors.AsType[*kernel.Invalid](err)
	if !ok || !strings.Contains(inv.Detail, detail) {
		return false
	}
	return pointer == "" || (len(inv.Errors) == 1 && inv.Errors[0].Pointer == pointer)
}

// TestUnitCreateVersionRefusals checks each refusal of a release, and
// that a refused release records no version and enqueues no job.
func TestUnitCreateVersionRefusals(t *testing.T) {
	const tests = "tests:\n  - name: a\n"
	for _, tc := range []struct {
		name   string
		number string
		setup  func(f *fixture)
		want   func(error) bool
	}{
		{"the module is unread", "", func(f *fixture) { f.modules.err = errBoom }, is(errBoom)},
		{"no source is bound", "", func(f *fixture) { f.svc = f.service(true, false, true) }, is(kernel.ErrUnavailable)},
		{
			"the commit is missing", "", func(f *fixture) { f.sources.resolveErr = registryapi.ErrRefNotFound },
			func(err error) bool { return invalid(err, "could not get the commit by SHA", "/commitSha") },
		},
		{"the commit is unread", "", func(f *fixture) { f.sources.resolveErr = errBoom }, is(errBoom)},
		{"the file is unread", "", func(f *fixture) { f.sources.fileErr = errBoom }, is(errBoom)},
		{
			"the tests are refused", "1.0.0", file("tests: 3\n"),
			func(err error) bool { return invalid(err, "tests: must be a list", "") },
		},
		{
			"the file's version is unknown", "", file("version: 3\n"),
			func(err error) bool {
				return invalid(err, "'3' is not a valid module config version in vpc module", "")
			},
		},
		{"the file is malformed", "", file("[\n"), func(err error) bool { return invalid(err, "", "") }},
		{"the file's number is malformed", "", file("module_version: x\n"), func(err error) bool { return invalid(err, "", "") }},
		{
			"the number is malformed", "x", func(*fixture) {},
			func(err error) bool { return invalid(err, "", "/version") },
		},
		{
			"a disabled module has tests", "", func(f *fixture) { f.modules.m.Disabled = true; file(tests)(f) },
			is(registryapi.ErrModuleDisabled),
		},
		{
			"no runs domain is bound", "", func(f *fixture) { f.svc = f.service(true, true, false); file(tests)(f) },
			is(kernel.ErrUnavailable),
		},
		{"a test's settings are refused", "", func(f *fixture) {
			f.runtime.err = &kernel.Invalid{Detail: "environment: refused"}
			file(tests)(f)
		}, func(err error) bool { return invalid(err, "tests[0]: environment: refused", "") }},
		{"a test's settings are unchecked", "", func(f *fixture) { f.runtime.err = errBoom; file(tests)(f) }, is(errBoom)},
		{"the held versions are unread", "", func(f *fixture) { f.store.errs["HeldVersions"] = errBoom }, is(errBoom)},
		{"the number is held", "", func(f *fixture) {
			f.store.held = []version.Held{{ID: kernel.NewULID(), Number: version.Number{Minor: 1}, State: version.StateActive}}
		}, func(err error) bool {
			return invalid(err, `version "0.1.0" already exists for vpc (commit: 0123456)`, "/version")
		}},
		{"the version is unwritten", "", func(f *fixture) { f.store.errs["CreateVersion"] = errBoom }, is(errBoom)},
		{"no object store is bound", "", func(f *fixture) { f.svc = f.service(false, true, true) }, is(kernel.ErrUnavailable)},
		{"the archive job is not enqueued", "", func(f *fixture) { f.jobs.errs["EnqueueTx"] = errBoom }, is(errBoom)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			tc.setup(f)
			_, err := f.svc.CreateVersion(t.Context(), registryapi.NewVersion{
				Account: f.modules.m.Account, Module: f.modules.m.ID, Number: tc.number,
			})
			if !tc.want(err) {
				t.Fatalf("CreateVersion = %v", err)
			}
			if len(f.jobs.enqueued) != 0 {
				t.Errorf("a refused release enqueued %d jobs", len(f.jobs.enqueued))
			}
		})
	}
}

// TestUnitCreateVersionNumbers checks a release's number: the caller's,
// else the file's, else the default, and that a release of a module
// with test cases carries them.
func TestUnitCreateVersionNumbers(t *testing.T) {
	for _, tc := range []struct {
		name, file, number, want string
		tests                    int
	}{
		{name: "no file", want: version.DefaultNumber},
		{name: "a file naming none", file: "version: 1\n", want: version.DefaultNumber},
		{name: "the file's number", file: "module_version: 1.2.3\n", want: "1.2.3"},
		{name: "the caller's number over a malformed file", file: "[\n", number: "2.0.0", want: "2.0.0"},
		{
			name: "the caller's number with tests", file: "module_version: 9.9.9\ntests:\n  - name: a\n  - name: b\n",
			number: "3.0.0", want: "3.0.0", tests: 2,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			if tc.file != "" {
				file(tc.file)(f)
			}
			v, err := f.svc.CreateVersion(t.Context(), registryapi.NewVersion{
				Account: f.modules.m.Account, Module: f.modules.m.ID, Number: tc.number, CommitSHA: "0123456",
			})
			if err != nil {
				t.Fatal(err)
			}
			if v.Number.String() != tc.want || v.State != version.StatePending || v.TestCount != tc.tests || v.VersionCount != tc.tests {
				t.Errorf("released %s %s with %d/%d tests, want %s PENDING with %d", v.Number, v.State, v.TestCount, v.VersionCount, tc.want, tc.tests)
			}
			if len(f.store.created) != 1 || len(f.jobs.enqueued) != 1 {
				t.Errorf("wrote %d versions and enqueued %d jobs, want one of each", len(f.store.created), len(f.jobs.enqueued))
			}
		})
	}
}

// TestUnitTriggerVersion checks that only a FAILED version of an enabled
// module is tested again, as a new PENDING version of its number.
func TestUnitTriggerVersion(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(f *fixture)
		want  func(error) bool
	}{
		{"the version is unread", func(f *fixture) { f.store.errs["Version"] = errBoom }, is(errBoom)},
		{"the version is not FAILED", func(*fixture) {}, is(version.ErrNotFound)},
		{"the module is unread", func(f *fixture) { f.store.v.State = version.StateFailed; f.modules.err = errBoom }, is(errBoom)},
		{
			"the module is disabled", func(f *fixture) { f.store.v.State = version.StateFailed; f.modules.m.Disabled = true },
			is(registryapi.ErrModuleDisabled),
		},
		{
			"no source is bound", func(f *fixture) { f.store.v.State = version.StateFailed; f.svc = f.service(true, false, true) },
			is(kernel.ErrUnavailable),
		},
		{"a FAILED version", func(f *fixture) { f.store.v.State = version.StateFailed }, is(nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			tc.setup(f)
			v, err := f.svc.TriggerVersion(t.Context(), by(f.store.v.Account, "someone"), f.store.v.Module, f.store.v.ID)
			if !tc.want(err) {
				t.Fatalf("TriggerVersion = %v", err)
			}
			if err == nil && (v.ID == f.store.v.ID || v.Number != f.store.v.Number || v.State != version.StatePending || v.TriggeredBy != "someone") {
				t.Errorf("TriggerVersion = %+v, want a new PENDING version of %s", v, f.store.v.Number)
			}
		})
	}
}

// TestUnitDeleteVersion checks that a version's deletion deletes its
// archive in the same transaction, and fails with either.
func TestUnitDeleteVersion(t *testing.T) {
	for _, tc := range []struct {
		name    string
		key     string
		setup   func(f *fixture)
		want    func(error) bool
		deleted int
	}{
		{"the version is not deleted", "k", func(f *fixture) { f.store.errs["DeleteVersion"] = errBoom }, is(errBoom), 0},
		{"a version with no archive", "", func(*fixture) {}, is(nil), 0},
		{"no object store is bound", "k", func(f *fixture) { f.svc = f.service(false, true, true) }, is(kernel.ErrUnavailable), 0},
		{"the archive is not deleted", "k", func(f *fixture) { f.objects.errs["Delete"] = errBoom }, is(errBoom), 0},
		{"a version with an archive", "k", func(*fixture) {}, is(nil), 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			f.store.v.ArchiveKey = tc.key
			tc.setup(f)
			if _, err := f.svc.Delete(t.Context(), by(f.store.v.Account, "someone"), f.store.v.Module, f.store.v.ID); !tc.want(err) {
				t.Fatalf("Delete = %v", err)
			}
			if len(f.objects.deleted) != tc.deleted {
				t.Errorf("deleted %v, want %d archives", f.objects.deleted, tc.deleted)
			}
		})
	}
	t.Run("archives of a deleted module", func(t *testing.T) {
		f := newFixture(t)
		f.store.keys = []string{"a", "b"}
		if err := f.svc.DeleteArchives(t.Context(), f.store.v.Account, f.store.v.Module); err != nil || len(f.objects.deleted) != 2 {
			t.Errorf("DeleteArchives = %v, deleted %v", err, f.objects.deleted)
		}
		f.objects.errs["Delete"] = errBoom
		if err := f.svc.DeleteArchives(t.Context(), f.store.v.Account, f.store.v.Module); !errors.Is(err, errBoom) {
			t.Errorf("DeleteArchives with a failing delete = %v", err)
		}
		f.store.errs["ArchiveKeys"] = errBoom
		if err := f.svc.DeleteArchives(t.Context(), f.store.v.Account, f.store.v.Module); !errors.Is(err, errBoom) {
			t.Errorf("DeleteArchives with unread keys = %v", err)
		}
	})
}

// TestUnitVersionReads checks the reads the service hands to its store:
// a version found by ID or by number, the ACTIVE count by default, and a
// page that reports whether another follows.
func TestUnitVersionReads(t *testing.T) {
	f := newFixture(t)
	acct, mod, id := f.store.v.Account, f.store.v.Module, f.store.v.ID
	if _, err := f.svc.FindVersion(t.Context(), acct, mod, id.String()); err != nil || f.store.foundID == nil || *f.store.foundID != id {
		t.Errorf("FindVersion by ID = %v, looked up %v", err, f.store.foundID)
	}
	if _, err := f.svc.FindVersion(t.Context(), acct, mod, "0.1.0"); err != nil || f.store.foundID != nil {
		t.Errorf("FindVersion by number = %v, looked up %v", err, f.store.foundID)
	}
	if _, err := f.svc.CountVersions(t.Context(), acct, mod, ""); err != nil || f.store.states[0] != version.StateActive {
		t.Errorf("CountVersions = %v, counted %v", err, f.store.states)
	}
	for _, read := range []func() error{
		func() error { _, err := f.svc.Version(t.Context(), acct, mod, id); return err },
		func() error { _, err := f.svc.Annotate(t.Context(), by(acct, "someone"), mod, id, nil); return err },
		func() error { _, err := f.svc.Yank(t.Context(), by(acct, "someone"), mod, id, nil); return err },
		func() error { _, err := f.svc.Current(t.Context(), acct, mod); return err },
		func() error { _, err := f.svc.Latest(t.Context(), acct, mod); return err },
		func() error {
			_, err := f.svc.Search(t.Context(), acct, mod, kernel.NewULID(), search.Input{})
			return err
		},
		func() error {
			_, err := f.svc.Suggest(t.Context(), acct, mod, kernel.NewULID(), search.SuggestionsInput{})
			return err
		},
	} {
		if err := read(); err != nil {
			t.Errorf("a read = %v", err)
		}
	}

	f.store.page2 = []version.Version{{}, {}, {}}
	got, more, err := f.svc.Versions(t.Context(), acct, mod, version.Page{Limit: 2})
	if err != nil || len(got) != 2 || !more || f.store.page.Limit != 3 {
		t.Errorf("Versions = %d, %v, %v after asking for %d", len(got), more, err, f.store.page.Limit)
	}
	f.store.page2 = f.store.page2[:1]
	if got, more, err = f.svc.Versions(t.Context(), acct, mod, version.Page{Limit: 2}); err != nil || len(got) != 1 || more {
		t.Errorf("the last page = %d, %v, %v", len(got), more, err)
	}
	f.store.errs["Versions"] = errBoom
	if _, _, err := f.svc.Versions(t.Context(), acct, mod, version.Page{Limit: 2}); !errors.Is(err, errBoom) {
		t.Errorf("Versions unread = %v", err)
	}

	f.store.runs = []version.TestRun{{Run: kernel.NewULID()}}
	if ids, err := f.svc.TestRuns(t.Context(), acct, mod, id); err != nil || len(ids) != 1 || ids[0] != f.store.runs[0].Run {
		t.Errorf("TestRuns = %v, %v", ids, err)
	}
	f.store.errs["TestRuns"] = errBoom
	if _, err := f.svc.TestRuns(t.Context(), acct, mod, id); !errors.Is(err, errBoom) {
		t.Errorf("TestRuns unread = %v", err)
	}
}

// is reports an error that is want, or no error when want is nil.
func is(want error) func(error) bool {
	return func(err error) bool {
		if want == nil {
			return err == nil
		}
		return errors.Is(err, want)
	}
}

// file sets the module's configuration file at the commit.
func file(text string) func(f *fixture) {
	return func(f *fixture) { f.sources.file, f.sources.hasFile = text, true }
}

// variables is a runtime configuration's environment of one variable.
func variables(name, value string) []runsapi.Variable {
	return []runsapi.Variable{{Name: name, Value: value}}
}
