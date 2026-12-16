package fake

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider"
)

// The labels a fake resource's owner, expiry and workflow run are read
// from.
const (
	OwnerLabel       = journal.OwnerLabel
	ExpiresAtLabel   = "io.infraweave.lab.expires-at"
	WorkflowRunLabel = "io.infraweave.lab.workflow-run"
)

// removedDirectory holds the records Remove took away, from which a
// lagging owner search still answers. Its leading dot keeps it apart from
// every kind.
const removedDirectory = ".removed"

// objectsDirectory holds each owner's object store, the objects below
// it at their keys. Its leading dot keeps it apart from every kind.
const objectsDirectory = ".objects"

// ErrKind is returned for a kind that is not a directory name of
// lowercase letters, digits and dashes.
var ErrKind = errors.New("a fake resource kind is lowercase letters, digits and dashes")

var (
	kindPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)
	unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._-]`)
)

// Record is one fake resource as its file holds it.
type Record struct {
	Kind   string            `json:"kind"`
	ID     string            `json:"id"`
	Scope  string            `json:"scope"`
	Labels map[string]string `json:"labels"`
	// State is a cluster's: ready, or anything else for not ready.
	State string `json:"state,omitempty"`
}

// Resource is the record as a provider reports it, its owner, expiry and
// workflow run read from its labels.
func (r Record) Resource() provider.Resource {
	return provider.Resource{
		Kind: r.Kind, ID: r.ID, Scope: r.Scope,
		Owner: r.Labels[OwnerLabel], ExpiresAt: r.Labels[ExpiresAtLabel], WorkflowRun: r.Labels[WorkflowRunLabel],
	}
}

// FileName is the base name of the file that holds the resource id: the
// id with every character outside [A-Za-z0-9._-] replaced by _, a dash,
// and the first 12 hex digits of the id's SHA-256, which keeps two ids
// that differ only in those characters apart. The fixture roots compute
// the same name in HCL.
func FileName(id string) string {
	sum := sha256.Sum256([]byte(id))
	return unsafeChars.ReplaceAllString(id, "_") + "-" + hex.EncodeToString(sum[:])[:12] + ".json"
}

// Cloud is a fake cloud: one JSON file per resource at
// <Directory>/<kind>/<FileName(id)>, which fake.Terraform and the fixture
// roots write and remove and Provider reads. It is safe for concurrent
// use within a process; between processes each file is replaced whole.
type Cloud struct {
	Directory string

	mu sync.Mutex
}

func (c *Cloud) path(kind, id string) string {
	return filepath.Join(c.Directory, kind, FileName(id))
}

func (c *Cloud) removedPath(kind, id string) string {
	return filepath.Join(c.Directory, removedDirectory, kind, FileName(id))
}

// Put writes r's file, replacing any record of the same kind and id.
func (c *Cloud) Put(r Record) error {
	if !kindPattern.MatchString(r.Kind) {
		return fmt.Errorf("%w: %q", ErrKind, r.Kind)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = os.Remove(c.removedPath(r.Kind, r.ID))
	return writeJSON(c.path(r.Kind, r.ID), r)
}

// Remove deletes the resource of kind called id; one already gone is not
// an error. The record is kept apart, for a Provider whose owner search
// lags.
func (c *Cloud) Remove(kind, id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok, err := readRecord(c.path(kind, id))
	if err != nil || !ok {
		return err
	}
	if err := writeJSON(c.removedPath(kind, id), r); err != nil {
		return err
	}
	if err := os.Remove(c.path(kind, id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("fake cloud: %w", err)
	}
	return nil
}

// Get returns the resource of kind called id, and whether it exists.
func (c *Cloud) Get(kind, id string) (Record, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return readRecord(c.path(kind, id))
}

// List returns every resource, sorted by kind and id.
func (c *Cloud) List() ([]Record, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return listRecords(c.Directory, func(name string) bool { return name != removedDirectory && name != objectsDirectory })
}

// removed returns the records Remove took away, sorted by kind and id.
func (c *Cloud) removed() ([]Record, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return listRecords(filepath.Join(c.Directory, removedDirectory), func(string) bool { return true })
}

// forget drops a removed record, once a lagging search has settled.
func (c *Cloud) forget(r Record) {
	c.mu.Lock()
	defer c.mu.Unlock()
	_ = os.Remove(c.removedPath(r.Kind, r.ID))
}

func listRecords(dir string, kind func(string) bool) ([]Record, error) {
	// Only a missing directory is an empty cloud. Windows answers ReadDir
	// of a file with a not-exist error, so the path is checked itself.
	info, err := os.Stat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err == nil && !info.IsDir() {
		return nil, fmt.Errorf("fake cloud: %s: %w", dir, syscall.ENOTDIR)
	}
	kinds, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("fake cloud: %w", err)
	}
	var out []Record
	for _, k := range kinds {
		if !k.IsDir() || !kind(k.Name()) {
			continue
		}
		files, err := os.ReadDir(filepath.Join(dir, k.Name()))
		if err != nil {
			return nil, fmt.Errorf("fake cloud: %w", err)
		}
		for _, f := range files {
			if f.IsDir() || !strings.HasSuffix(f.Name(), ".json") {
				continue
			}
			r, ok, err := readRecord(filepath.Join(dir, k.Name(), f.Name()))
			if err != nil {
				return nil, err
			}
			if ok {
				out = append(out, r)
			}
		}
	}
	slices.SortFunc(out, func(a, b Record) int {
		return strings.Compare(a.Kind+"\x00"+a.ID, b.Kind+"\x00"+b.ID)
	})
	return out, nil
}

func readRecord(path string) (Record, bool, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // the fake cloud's own files
	if errors.Is(err, fs.ErrNotExist) {
		return Record{}, false, nil
	}
	if err != nil {
		return Record{}, false, fmt.Errorf("fake cloud: %w", err)
	}
	var r Record
	if err := json.Unmarshal(raw, &r); err != nil {
		return Record{}, false, fmt.Errorf("fake cloud: %s: %w", filepath.Base(path), err)
	}
	return r, true, nil
}

// writeJSON replaces path whole: a temporary file beside it, renamed over
// it, so a reader in another process never sees half a record.
func writeJSON(path string, v any) error {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Errorf("fake cloud: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("fake cloud: %w", err)
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".write-*")
	if err != nil {
		return fmt.Errorf("fake cloud: %w", err)
	}
	_, err = f.Write(append(raw, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return fmt.Errorf("fake cloud: %w", err)
	}
	return nil
}

// PutObject writes the object key of owner's object store, replacing
// one already there. A key is slash-separated and stays below the
// store.
func (c *Cloud) PutObject(owner, key string, data []byte) error {
	path, err := c.objectPath(owner, key)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("fake cloud: %w", err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return fmt.Errorf("fake cloud: %w", err)
	}
	return nil
}

// Objects returns the keys of owner's objects below prefix/, sorted.
func (c *Cloud) Objects(owner, prefix string) ([]string, error) {
	root, err := c.objectPath(owner, prefix)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var keys []string
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			rel, rerr := filepath.Rel(filepath.Join(c.Directory, objectsDirectory, owner), p)
			if rerr != nil {
				return fmt.Errorf("%w: %w", ErrObjectKey, rerr)
			}
			keys = append(keys, filepath.ToSlash(rel))
		}
		return nil
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("fake cloud: %w", err)
	}
	slices.Sort(keys)
	return keys, nil
}

// Object reads the object key of owner's object store.
func (c *Cloud) Object(owner, key string) ([]byte, error) {
	path, err := c.objectPath(owner, key)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	raw, err := os.ReadFile(path) //nolint:gosec // the fake cloud's own files
	if err != nil {
		return nil, fmt.Errorf("fake cloud: %w", err)
	}
	return raw, nil
}

// DeleteObject removes the object key of owner's object store; one
// already gone is not an error.
func (c *Cloud) DeleteObject(owner, key string) error {
	path, err := c.objectPath(owner, key)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("fake cloud: %w", err)
	}
	return nil
}

// ErrObjectKey is returned for an owner or key that would leave the
// owner's object store.
var ErrObjectKey = errors.New("a fake object key is a relative slash-separated path")

func (c *Cloud) objectPath(owner, key string) (string, error) {
	if !fs.ValidPath(owner) || strings.Contains(owner, "/") || owner == "." || !fs.ValidPath(key) {
		return "", fmt.Errorf("%w: %q of %q", ErrObjectKey, key, owner)
	}
	return filepath.Join(c.Directory, objectsDirectory, owner, filepath.FromSlash(key)), nil
}
