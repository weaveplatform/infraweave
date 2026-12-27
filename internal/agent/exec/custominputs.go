package exec

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// customInputSuffix ends the name of a file whose JSON object a run hands
// its plan policies; the name before it is the object's key.
const customInputSuffix = ".custom.spacelift.json"

// maxCustomInputs bounds the files' total size.
const maxCustomInputs = 26214400

// customInputsSizeError is the total size of files over maxCustomInputs.
type customInputsSizeError int64

func (e customInputsSizeError) Error() string {
	return fmt.Sprintf("total size of custom policy inputs is %d bytes, which is more than the limit of %d bytes", int64(e), int64(maxCustomInputs))
}

// customInputs reads the project root's custom plan policy input files, by
// key, and says in the run's log which it found. Any file whose content is
// not one JSON object fails them all, so a policy never judges a part of what
// the run handed it.
//
// ref: Spacelift as observed, 2026-12-27: the files it reads, its log lines, its total size limit, and that null is taken as an object
func (r *run) customInputs() (map[string]json.RawMessage, error) {
	_, _ = io.WriteString(r.log, "Loading custom plan policy inputs...\n")
	inputs, err := readCustomInputs(r.dir)
	if err != nil {
		_, _ = fmt.Fprintf(r.log, "Failed to load custom plan policy inputs: %v\n", err)
		return nil, err
	}
	noun := "inputs"
	if len(inputs.keys) == 1 {
		noun = "input"
	}
	line := fmt.Sprintf("%d custom plan policy %s found", len(inputs.keys), noun)
	if len(inputs.keys) > 0 {
		line += ": " + strings.Join(inputs.keys, ", ")
	}
	_, _ = io.WriteString(r.log, line+"\n")
	return inputs.documents, nil
}

// customDocuments are the files' documents by key, and their keys in order.
type customDocuments struct {
	keys      []string
	documents map[string]json.RawMessage
}

func readCustomInputs(dir string) (customDocuments, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return customDocuments{}, fmt.Errorf("read the project root: %w", err)
	}
	var names []string
	var total int64
	for _, e := range entries {
		if !strings.HasSuffix(e.Name(), customInputSuffix) {
			continue
		}
		// Stat follows a link, so a link to a file is read as the file.
		info, err := os.Stat(filepath.Join(dir, e.Name()))
		if err != nil {
			return customDocuments{}, fmt.Errorf("read custom policy input file %s: %w", e.Name(), err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		names = append(names, e.Name())
		total += info.Size()
	}
	if total > maxCustomInputs {
		return customDocuments{}, customInputsSizeError(total)
	}
	out := customDocuments{documents: make(map[string]json.RawMessage, len(names))}
	left := int64(maxCustomInputs)
	for _, name := range names {
		raw, err := readUpTo(filepath.Join(dir, name), left+1)
		if err != nil {
			return customDocuments{}, fmt.Errorf("read custom policy input file %s: %w", name, err)
		}
		if left -= int64(len(raw)); left < 0 {
			return customDocuments{}, customInputsSizeError(maxCustomInputs - left)
		}
		var object map[string]any
		if err := json.Unmarshal(raw, &object); err != nil {
			return customDocuments{}, fmt.Errorf("failed to unmarshal as a JSON object custom policy input file %s: %w", name, err)
		}
		key := strings.TrimSuffix(name, customInputSuffix)
		out.keys, out.documents[key] = append(out.keys, key), raw
	}
	return out, nil
}

// readUpTo reads at most limit bytes of the file at path, which may have
// grown since it was measured.
func readUpTo(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err //nolint:wrapcheck // names the path
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit)) //nolint:wrapcheck // names the path
}
