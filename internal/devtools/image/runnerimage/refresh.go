package runnerimage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"

	"github.com/weaveplatform/infraweave/internal/devtools/image"
)

// The upstream record and the lock's paths below Directory.
const (
	upstreamFile = "upstream.json"
	versionsFile = "versions.json"
	lockFile     = "images.lock.json"
	ansibleLock  = "runner-ansible/requirements.lock"
)

// Refresh adds every stable upstream release published since
// upstream.json's boundary that it has not seen to versions.json: the
// newest becomes its tool's default unless the default is newer, which
// keeps its previous version, and the others become the tool's approved
// other versions, built and released beside it. ansible-core's versions
// each get their dependency lock. rebuild also moves the base to the
// newest Alpine release, pinned by its digest. Either advances the
// revision, and Generate renders the new pins.
//
// Refresh changes nothing while images.lock.json records another recipe
// than the tree's, since that recipe's publication and pin pull request
// are pending, and nothing when it finds no release and rebuild is false.
// Every lookup finishes before the first file is written, so a failure
// leaves every file as it was. versions.json and upstream.json are edited
// as documents, so a key Refresh does not know survives.
func Refresh(ctx context.Context, t image.Tools, u Upstream, root string, rebuild bool) error {
	in, err := ReadInputs(root)
	if err != nil {
		return err
	}
	dir := filepath.Join(root, filepath.FromSlash(Directory))
	waiting, err := awaitingPublication(root)
	if err != nil || waiting {
		if waiting {
			return say(t.Stdout, "Previous recipe is awaiting successful publication and its pin PR; no overlapping update.")
		}
		return err
	}
	data, err := readDocument(filepath.Join(dir, versionsFile))
	if err != nil {
		return err
	}
	state, err := readDocument(filepath.Join(dir, upstreamFile))
	if err != nil {
		return err
	}
	since, _ := state["since"].(string)
	seen, tools := field(state, "seen"), field(data, "tools")
	if seen == nil || tools == nil {
		return fmt.Errorf("%w: upstream.json needs seen and versions.json tools", ErrRunnerImage)
	}
	d := &discovery{
		tools: tools, seen: seen, cohorts: map[string]any{},
		pending: map[string]string{}, updates: map[string][]string{},
	}
	for _, tool := range UpstreamTools {
		known := stringList(seen[tool])
		found, err := u.Releases(ctx, tool, since)
		if err != nil {
			return err
		}
		versions := newVersions(found, known)
		if len(versions) == 0 {
			continue
		}
		entries, err := d.lookUp(ctx, t, u, in.Base, tool, versions)
		if err != nil {
			return err
		}
		d.add(tool, known, versions, entries)
	}
	if len(d.updates) == 0 && !rebuild {
		return say(t.Stdout, "No new stable upstream releases; no PR or image rebuild.")
	}
	base := in.Base
	if rebuild {
		if base, err = newestAlpine(ctx, t, u); err != nil {
			return err
		}
		data["base"] = base
	}
	data["revision"] = json.Number(strconv.Itoa(in.Revision + 1))
	data["cohorts"] = d.cohorts
	if _, ok := d.updates["ansible"]; ok || rebuild {
		selected := versionOf(field(tools, "ansible"))
		lock, ok := d.pending[cohortLock(selected)]
		if !ok {
			if lock, err = AnsibleLock(ctx, t, u, selected, base); err != nil {
				return err
			}
		}
		d.pending[ansibleLock] = lock
	}
	if err := writeAll(dir, d.pending, map[string]map[string]any{versionsFile: data, upstreamFile: state}); err != nil {
		return err
	}
	if err := Generate(root, false); err != nil {
		return err
	}
	return printJSON(t.Stdout, struct {
		NewReleases map[string][]string `json:"new_releases"` //nolint:tagliatelle // the workflow log's established spelling
		Revision    int                 `json:"revision"`
		Rebuild     bool                `json:"rebuild"`
	}{d.updates, in.Revision + 1, rebuild})
}

// discovery is what a refresh has found so far: the edited tools of
// versions.json and seen versions of upstream.json, the other versions
// of each tool with a release, the files to write below Directory, and
// each tool's new versions.
type discovery struct {
	tools, seen, cohorts map[string]any
	pending              map[string]string
	updates              map[string][]string
}

// lookUp is an entry of versions.json for each new version of tool: with
// its official checksums, or for ansible-core with its dependency lock,
// resolved on base, as a file to write.
func (d *discovery) lookUp(ctx context.Context, t image.Tools, u Upstream, base, tool string, versions []string) ([]map[string]any, error) {
	entries := make([]map[string]any, 0, len(versions))
	for _, version := range versions {
		entry := map[string]any{"version": version}
		if tool == "ansible" {
			lock, err := AnsibleLock(ctx, t, u, version, base)
			if err != nil {
				return nil, err
			}
			d.pending[cohortLock(version)] = lock
		} else {
			sums, err := u.Checksums(ctx, tool, version)
			if err != nil {
				return nil, err
			}
			entry["sha256"] = sums
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

// add records the new versions of tool and their entries: the newest
// replaces the default when it is newer, keeping the default's previous
// version, and the others become the tool's other versions.
func (d *discovery) add(tool string, known, versions []string, entries []map[string]any) {
	current, _ := d.tools[tool].(map[string]any)
	// The first of equal versions wins, so a release already the default
	// leaves its entry as it is.
	latest, replaced := current, false
	for _, entry := range entries {
		if byVersion(versionOf(entry), versionOf(latest)) > 0 {
			latest, replaced = entry, true
		}
	}
	if replaced {
		if previous, ok := current["previous"]; ok {
			latest["previous"] = previous
		}
		d.tools[tool] = latest
	}
	others := []any{}
	for _, entry := range entries {
		if versionOf(entry) != versionOf(latest) {
			others = append(others, entry)
		}
	}
	d.cohorts[tool] = others
	all := slices.Concat(known, versions)
	slices.SortFunc(all, byVersion)
	d.seen[tool] = anys(slices.Compact(all))
	d.updates[tool] = versions
}

// writeAll writes files, text by its path below dir, creating directories,
// then docs, JSON documents by their path below dir.
func writeAll(dir string, files map[string]string, docs map[string]map[string]any) error {
	for _, rel := range slices.Sorted(maps.Keys(files)) {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil { //nolint:gosec // a directory of the repository
			return fmt.Errorf("%w: %w", ErrRunnerImage, err)
		}
		if err := os.WriteFile(p, []byte(files[rel]), 0o644); err != nil { //nolint:gosec // a lock in the repository
			return fmt.Errorf("%w: %w", ErrRunnerImage, err)
		}
	}
	for _, rel := range slices.Sorted(maps.Keys(docs)) {
		if err := writeDocument(filepath.Join(dir, rel), docs[rel]); err != nil {
			return err
		}
	}
	return nil
}

// VerifyUpstreams reads each tool's releases since upstream.json's
// boundary, without changing a file, and refuses a default version whose
// published checksums differ from versions.json's. It prints one JSON line
// per tool.
func VerifyUpstreams(ctx context.Context, t image.Tools, u Upstream, root string) error {
	in, err := ReadInputs(root)
	if err != nil {
		return err
	}
	state, err := readDocument(filepath.Join(root, filepath.FromSlash(Directory), upstreamFile))
	if err != nil {
		return err
	}
	since, _ := state["since"].(string)
	for _, tool := range UpstreamTools {
		versions, err := u.Releases(ctx, tool, since)
		if err != nil {
			return err
		}
		selected := in.Tools[tool]
		if tool != "ansible" {
			sums, err := u.Checksums(ctx, tool, selected.Version)
			if err != nil {
				return err
			}
			if !equalSums(sums, selected.SHA256) {
				return fmt.Errorf("%w: %s: official checksums differ from the selected build inputs", ErrRunnerImage, tool)
			}
		}
		err = printJSON(t.Stdout, struct {
			Tool       string   `json:"tool"`
			Discovered []string `json:"discovered_stable_releases"` //nolint:tagliatelle // the workflow log's established spelling
			Selected   string   `json:"selected_version"`           //nolint:tagliatelle // the workflow log's established spelling
			Verified   bool     `json:"verified"`
		}{tool, versions, selected.Version, true})
		if err != nil {
			return err
		}
	}
	return nil
}

// awaitingPublication reports whether images.lock.json records an image
// of another recipe than the tree's: a revision whose publication and pin
// pull request have not finished.
func awaitingPublication(root string) (bool, error) {
	path := filepath.Join(root, filepath.FromSlash(Directory), lockFile)
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	lock, err := ReadLock(path)
	if err != nil {
		return false, err
	}
	recipe, err := Recipe(root)
	if err != nil {
		return false, err
	}
	for _, entry := range lock.Images {
		if entry.Recipe != recipe {
			return true, nil
		}
	}
	return false, nil
}

// newestAlpine is the newest stable Alpine release Docker Hub lists among
// the 100 tags updated last, pinned by its index digest.
func newestAlpine(ctx context.Context, t image.Tools, u Upstream) (string, error) {
	var tags struct {
		Results []struct {
			Name string `json:"name"`
		} `json:"results"`
	}
	u = u.resolved()
	if err := u.fetchJSON(ctx, u.DockerHub+"/v2/repositories/library/alpine/tags?page_size=100&ordering=last_updated", nil, &tags); err != nil {
		return "", err
	}
	var newest string
	for _, tag := range tags.Results {
		if stableVersion.MatchString(tag.Name) && (newest == "" || byVersion(tag.Name, newest) > 0) {
			newest = tag.Name
		}
	}
	if newest == "" {
		return "", fmt.Errorf("%w: Docker Hub lists no stable alpine tag", ErrRunnerImage)
	}
	raw, err := t.DockerOutput(ctx, "buildx", "imagetools", "inspect", "alpine:"+newest, "--format", "{{json .Manifest}}")
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	var manifest struct {
		Digest string `json:"digest"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return "", fmt.Errorf("%w: alpine:%s manifest: %w", ErrRunnerImage, newest, err)
	}
	base := "alpine:" + newest + "@" + manifest.Digest
	if !pinnedBase.MatchString(base) {
		return "", fmt.Errorf("%w: base must have a version and digest: %s", ErrRunnerImage, base)
	}
	return base, nil
}

// cohortLock is the dependency lock of ansible-core version below
// Directory.
func cohortLock(version string) string { return "runner-ansible/cohorts/" + version + ".lock" }

// newVersions are the versions of found that known lacks, once each, in
// version order.
func newVersions(found, known []string) []string {
	versions := make([]string, 0, len(found))
	for _, v := range found {
		if !slices.Contains(known, v) && !slices.Contains(versions, v) {
			versions = append(versions, v)
		}
	}
	slices.SortFunc(versions, byVersion)
	return versions
}

// versionOf is a tool entry's version.
func versionOf(entry map[string]any) string {
	v, _ := entry["version"].(string)
	return v
}

func equalSums(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// field is m[key] as an object, or nil.
func field(m map[string]any, key string) map[string]any {
	o, _ := m[key].(map[string]any)
	return o
}

// stringList is a document's list of strings.
func stringList(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, e := range list {
		if s, ok := e.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func anys(list []string) []any {
	out := make([]any, len(list))
	for i, s := range list {
		out[i] = s
	}
	return out
}

// readDocument reads the JSON object at path, keeping each number's
// spelling.
func readDocument(path string) (map[string]any, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // a document of the repository's deploy/images
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc map[string]any
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrRunnerImage, path, err)
	}
	return doc, nil
}

// writeDocument writes doc as deploy/images' JSON documents are spelled:
// keys sorted, a two-space indent and a final newline.
func writeDocument(path string, doc map[string]any) error {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return fmt.Errorf("%w: %s: %w", ErrRunnerImage, path, err)
	}
	if err := os.WriteFile(path, out.Bytes(), 0o644); err != nil { //nolint:gosec // a document of the repository
		return fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	return nil
}

// printJSON prints v as one JSON line to w.
func printJSON(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	return say(w, string(raw))
}

// say prints line to w.
func say(w io.Writer, line string) error {
	if w == nil {
		w = io.Discard
	}
	if _, err := fmt.Fprintln(w, line); err != nil {
		return fmt.Errorf("%w: %w", ErrRunnerImage, err)
	}
	return nil
}
