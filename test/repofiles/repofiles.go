package repofiles

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime/debug"
	"strings"
	"sync"
	"testing"
)

// EnvVar names the directory recorded runs write their reads to.
const EnvVar = "INFRAWEAVE_TEST_READS"

// Kind is what a recorded read touched.
type Kind string

// The kinds of read: a file's contents, or a directory's listing.
const (
	KindFile Kind = "file"
	KindDir  Kind = "dir"
)

// Record is one line of a test binary's recording.
type Record struct {
	// Package is the test binary's package directory, relative to the
	// module root and slash-separated.
	Package string `json:"package"`
	// Path is what it read, relative to the module root and
	// slash-separated.
	Path string `json:"path"`
	Kind Kind   `json:"kind"`
}

// startDir is captured while the package initialises, before any test
// can call t.Chdir, so it is the directory go test started the binary in.
var startDir, startErr = os.Getwd()

var current = sync.OnceValues(func() (*session, error) {
	if startErr != nil {
		return nil, fmt.Errorf("repofiles: working directory: %w", startErr)
	}
	info, _ := debug.ReadBuildInfo()
	return newSession(startDir, binaryPackage(info), os.Getenv(EnvVar))
})

// binaryPackage is the directory, relative to the module root and
// slash-separated, of the package whose test binary info describes: "."
// for the module's root package, and "" when info names no package of its
// main module, as for a test of files named on the command line.
func binaryPackage(info *debug.BuildInfo) string {
	if info == nil || info.Main.Path == "" {
		return ""
	}
	pkg, ok := strings.CutSuffix(info.Path, ".test")
	if !ok {
		return ""
	}
	if pkg == info.Main.Path {
		return "."
	}
	below, ok := strings.CutPrefix(pkg, info.Main.Path+"/")
	if !ok {
		return ""
	}
	return below
}

// rootAbove is cwd with below's elements taken off its end, or false when
// below is "" or cwd does not end in its elements.
func rootAbove(cwd, below string) (string, bool) {
	root := filepath.Clean(cwd)
	switch below {
	case "":
		return "", false
	case ".":
		return root, true
	}
	elems := strings.Split(below, "/")
	for i := len(elems) - 1; i >= 0; i-- {
		parent := filepath.Dir(root)
		if filepath.Base(root) != elems[i] || parent == root {
			return "", false
		}
		root = parent
	}
	return root, true
}

func defaultSession(tb testing.TB) *session {
	tb.Helper()
	s, err := current()
	if err != nil {
		tb.Fatal(err)
	}
	return s
}

// Read returns the contents of the file at p, as os.ReadFile does.
func Read(tb testing.TB, p string) ([]byte, error) {
	tb.Helper()
	return defaultSession(tb).read(tb, p)
}

// Open opens the file at p for reading, as os.Open does.
func Open(tb testing.TB, p string) (*os.File, error) {
	tb.Helper()
	return defaultSession(tb).open(tb, p)
}

// FS returns the tree rooted at dir, as os.DirFS does. Within the module
// it records each file opened or read through it, and each directory
// listed.
func FS(tb testing.TB, dir string) fs.FS {
	tb.Helper()
	return defaultSession(tb).fs(tb, dir)
}

// Walk walks the tree rooted at dir, as filepath.WalkDir does, and records
// dir. As the module root records its listing alone, a walk of the root
// also records each top-level directory it enters. fn receives dir joined with each path below it: slash-separated
// and relative to the module root when dir is relative, so that it can
// hand the path back to Read.
func Walk(tb testing.TB, dir string, fn fs.WalkDirFunc) error {
	tb.Helper()
	return defaultSession(tb).walk(tb, dir, fn)
}

// Root returns the module root's absolute path.
func Root(tb testing.TB) string {
	tb.Helper()
	return defaultSession(tb).root
}

// session is one test binary's view: its module, its package and where it
// records.
type session struct {
	root string
	pkg  string
	// dir is the recording directory, or "" when recording is off.
	dir string

	mu   sync.Mutex
	seen map[Record]bool
	out  *os.File
	// pkgDirs caches whether a module directory holds a package or module
	// of its own.
	pkgDirs map[string]bool
}

var errNoModule = errors.New("repofiles: no go.mod")

// newSession is the session of a test binary started in cwd, whose package
// lies at below under the module root, as binaryPackage gives it, and
// which records to dir. The root is cwd less below, so the session stats
// no go.mod: Go's test cache keys a test on the size and time of every
// file it stats, and a stat of the root's go.mod would rerun every test
// that reads through repofiles whenever a dependency changes, though no
// test reads go.mod by finding the root. When cwd does not end in below,
// or below is unknown, the root is the nearest directory at or above cwd
// that holds a go.mod.
func newSession(cwd, below, dir string) (*session, error) {
	root, ok := rootAbove(cwd, below)
	if !ok {
		var err error
		if root, err = goModAbove(cwd); err != nil {
			return nil, err
		}
	}
	if dir != "" && !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("repofiles: %s=%q is not an absolute directory", EnvVar, dir)
	}
	pkg, _ := filepath.Rel(root, filepath.Clean(cwd))
	return &session{root: root, pkg: filepath.ToSlash(pkg), dir: dir, seen: map[Record]bool{}, pkgDirs: map[string]bool{}}, nil
}

// goModAbove is the nearest directory at or above cwd that holds a go.mod.
func goModAbove(cwd string) (string, error) {
	root := filepath.Clean(cwd)
	for {
		if info, err := os.Stat(filepath.Join(root, "go.mod")); err == nil && !info.IsDir() {
			return root, nil
		}
		parent := filepath.Dir(root)
		if parent == root {
			return "", fmt.Errorf("%w in %s or above", errNoModule, cwd)
		}
		root = parent
	}
}

// resolve returns p's absolute path and, when it lies in the module, its
// slash-separated path relative to the module root.
func (s *session) resolve(p string) (abs, rel string, inModule bool) {
	abs = filepath.Clean(p)
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(s.root, abs)
	}
	r, err := filepath.Rel(s.root, abs)
	if err != nil || r == ".." || strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return abs, "", false
	}
	return abs, filepath.ToSlash(r), true
}

func (s *session) read(tb testing.TB, p string) ([]byte, error) {
	tb.Helper()
	abs, rel, in := s.resolve(p)
	if in {
		s.record(tb, rel, KindFile)
	}
	return os.ReadFile(abs) //nolint:forbidigo // this is the helper
}

func (s *session) open(tb testing.TB, p string) (*os.File, error) {
	tb.Helper()
	abs, rel, in := s.resolve(p)
	if in {
		s.record(tb, rel, KindFile)
	}
	return os.Open(abs) //nolint:forbidigo // this is the helper
}

func (s *session) fs(tb testing.TB, dir string) fs.FS {
	tb.Helper()
	abs, rel, in := s.resolve(dir)
	if !in {
		return os.DirFS(abs) //nolint:forbidigo // this is the helper
	}
	return &recordingFS{tb: tb, s: s, base: rel, fsys: os.DirFS(abs)} //nolint:forbidigo // this is the helper
}

func (s *session) walk(tb testing.TB, dir string, fn fs.WalkDirFunc) error {
	tb.Helper()
	abs, rel, in := s.resolve(dir)
	if in {
		s.record(tb, rel, KindDir)
	}
	shown := func(p string) string {
		if filepath.IsAbs(dir) {
			return p
		}
		below, _ := filepath.Rel(abs, p)
		return path.Join(filepath.ToSlash(dir), filepath.ToSlash(below))
	}
	return filepath.WalkDir(abs, func(p string, d fs.DirEntry, err error) error {
		if in && rel == "." && d != nil && d.IsDir() && filepath.Dir(p) == abs {
			s.record(tb, filepath.ToSlash(d.Name()), KindDir)
		}
		return fn(shown(p), d, err)
	})
}

// record appends rel to the binary's recording unless recording is off,
// the read is the package's own, or it was recorded already. The module
// root is recorded as ".", and only as a listing: the read map holds it
// for the names directly at the root, not for the tree below. A name
// holding a backslash, which no repository path does, is not recorded. A
// failed write fails the test with Errorf, which any goroutine may call.
func (s *session) record(tb testing.TB, rel string, kind Kind) {
	tb.Helper()
	if s.dir == "" || (rel == "." && kind != KindDir) || strings.Contains(rel, `\`) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r := Record{Package: s.pkg, Path: rel, Kind: kind}
	if s.seen[r] || s.own(rel, kind) {
		return
	}
	if s.out == nil {
		f, err := os.CreateTemp(s.dir, strings.ReplaceAll(s.pkg, "/", "_")+"-*.jsonl")
		if err != nil {
			tb.Errorf("repofiles: recording reads: %v", err)
			return
		}
		s.out = f
	}
	line, _ := json.Marshal(r)
	if _, err := s.out.Write(append(line, '\n')); err != nil {
		tb.Errorf("repofiles: recording reads: %v", err)
		return
	}
	s.seen[r] = true
}

// own reports whether rel belongs to the session's package: it lies in
// the package's directory and no directory between them holds a package
// or module of its own. Below a directory the go command ignores, testdata
// or a name starting with . or _, nothing is a package.
func (s *session) own(rel string, kind Kind) bool {
	if s.pkg != "." && rel != s.pkg && !strings.HasPrefix(rel, s.pkg+"/") {
		return false
	}
	below := strings.TrimPrefix(strings.TrimPrefix(rel, s.pkg), "/")
	if s.pkg == "." {
		below = rel
	}
	segments := strings.Split(below, "/")
	if kind == KindFile {
		segments = segments[:len(segments)-1]
	}
	dir := s.pkg
	for _, seg := range segments {
		if seg == "" || seg == "testdata" || strings.HasPrefix(seg, ".") || strings.HasPrefix(seg, "_") {
			return true
		}
		dir = path.Join(dir, seg)
		if s.holdsPackage(dir) {
			return false
		}
	}
	return true
}

func (s *session) holdsPackage(dir string) bool {
	if held, ok := s.pkgDirs[dir]; ok {
		return held
	}
	entries, _ := os.ReadDir(filepath.Join(s.root, filepath.FromSlash(dir)))
	held := false
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() && (name == "go.mod" || strings.HasSuffix(name, ".go")) {
			held = true
			break
		}
	}
	s.pkgDirs[dir] = held
	return held
}

// recordingFS is a directory of the module that records what is read
// through it.
type recordingFS struct {
	tb   testing.TB
	s    *session
	base string
	fsys fs.FS
}

var (
	_ fs.ReadFileFS = (*recordingFS)(nil)
	_ fs.ReadDirFS  = (*recordingFS)(nil)
	_ fs.StatFS     = (*recordingFS)(nil)
)

func (r *recordingFS) full(name string) string {
	if r.base == "." {
		return name
	}
	return path.Join(r.base, name)
}

// Open records a directory opened, which is opened to be listed, as a
// directory, and anything else as a file.
func (r *recordingFS) Open(name string) (fs.File, error) {
	f, err := r.fsys.Open(name)
	kind := KindFile
	if err == nil {
		if info, statErr := f.Stat(); statErr == nil && info.IsDir() {
			kind = KindDir
		}
	}
	if fs.ValidPath(name) {
		r.s.record(r.tb, r.full(name), kind)
	}
	return f, err
}

func (r *recordingFS) ReadFile(name string) ([]byte, error) {
	if fs.ValidPath(name) {
		r.s.record(r.tb, r.full(name), KindFile)
	}
	b, err := fs.ReadFile(r.fsys, name)
	return b, err
}

func (r *recordingFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if fs.ValidPath(name) {
		r.s.record(r.tb, r.full(name), KindDir)
	}
	entries, err := fs.ReadDir(r.fsys, name)
	return entries, err
}

// Stat records a file, whose existence the test depends on, and not a
// directory, whose existence a change of its files leaves alone.
func (r *recordingFS) Stat(name string) (fs.FileInfo, error) {
	info, err := fs.Stat(r.fsys, name)
	if fs.ValidPath(name) && (err != nil || !info.IsDir()) {
		r.s.record(r.tb, r.full(name), KindFile)
	}
	return info, err
}
