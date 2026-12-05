package evidence

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// Directory is the subdirectory of a suite run's directory that holds what
// the run publishes.
const Directory = "evidence"

// PrivateFileLimit is the largest private input file ReadPrivate accepts,
// matching cloudlab.py's SETUP_FILE_LIMIT.
const PrivateFileLimit = 16384

// ErrNotPrivate is returned for a private input that is not a private
// regular file of a bounded size holding names and nonempty strings.
var ErrNotPrivate = errors.New("not a private input")

// WritePrivate writes data to path, creating the file readable by its owner
// alone. An existing file keeps its mode, as cloudlab.py's write_json opener
// does.
func WritePrivate(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}

// MarshalJSON renders value as cloudlab.py's write_json does: indented by two
// spaces, without HTML escaping, with a final newline.
func MarshalJSON(value any) ([]byte, error) { return marshal(value) }

// Publish writes value to evidence/name below directory, redacted by r: a
// string as it is, anything else as indented JSON with a final newline. The
// evidence directory is its owner's alone, and so is the file.
func Publish(directory, name string, value any, r *Redactor) error {
	dir := filepath.Join(directory, Directory)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return fmt.Errorf("evidence directory: %w", err)
	}
	var text string
	if s, ok := value.(string); ok {
		text = r.Redact(s)
	} else {
		rendered, err := r.RedactJSON(value)
		if err != nil {
			return fmt.Errorf("publish %s: %w", name, err)
		}
		text = rendered + "\n"
	}
	return WritePrivate(filepath.Join(dir, name), []byte(text))
}

// ReadPrivate reads one private input file, which where names in errors: a
// regular file no one but its owner may read or write, of at most
// PrivateFileLimit bytes, holding a JSON object of nonempty strings.
// Windows reports no owner-only mode, so there every file is refused.
func ReadPrivate(path, where string) (map[string]string, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("%w: %s is unreadable", ErrNotPrivate, where)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || info.Size() > PrivateFileLimit {
		return nil, fmt.Errorf("%w: %s must be a private (0600) regular file of at most 16 KiB", ErrNotPrivate, where)
	}
	raw, err := os.ReadFile(path) //nolint:gosec // the caller names its own private input
	if err != nil {
		return nil, fmt.Errorf("%w: %s is unreadable", ErrNotPrivate, where)
	}
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil || value == nil {
		return nil, fmt.Errorf("%w: %s is not a JSON object", ErrNotPrivate, where)
	}
	out := make(map[string]string, len(value))
	for k, v := range value {
		s, ok := v.(string)
		if !ok || s == "" {
			return nil, fmt.Errorf("%w: %s must map names to nonempty strings", ErrNotPrivate, where)
		}
		out[k] = s
	}
	return out, nil
}
