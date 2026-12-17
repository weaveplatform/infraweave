package trace

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// File is the name of the acceptance harness's progress trace.
const File = "progress.jsonl"

// Fields are the record fields a snapshot keeps, in the order it prints
// them; every other field, the request bodies and errors among them, is
// dropped.
var Fields = []string{"at", "event", "scenario", "uri", "step", "failed", "seconds", "exitCode"}

// The bounds of a snapshot: the bytes read from the end of each trace, the
// traces read, and the runes kept of each string.
const (
	TailBytes = 16384
	MaxTraces = 8
	MaxRunes  = 240
)

// Interval is how often Watch prints a snapshot.
const Interval = 30 * time.Second

// Prefix starts every line Watch prints.
const Prefix = "acceptance progress "

// Field is one kept field of a record: a JSON string, number or boolean.
type Field struct {
	Key   string
	Value json.RawMessage
}

// Trace is the newest complete record of one trace file: File is its path
// relative to the watched directory.
type Trace struct {
	File   string
	Fields []Field
}

// Snapshot is what one look at a directory finds.
type Snapshot struct {
	Traces []Trace
}

// Phase is observing once a trace holds a record, and
// waiting-for-progress before.
func (s Snapshot) Phase() string {
	if len(s.Traces) > 0 {
		return "observing"
	}
	return "waiting-for-progress"
}

// Take reads the newest complete record of each of the first MaxTraces
// trace files under directory, in path order. A directory or file that
// cannot be read contributes nothing.
func Take(directory string) Snapshot {
	var paths []string
	_ = filepath.WalkDir(directory, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == File {
			paths = append(paths, p)
		}
		return nil
	})
	slices.SortFunc(paths, func(a, b string) int {
		return slices.Compare(strings.Split(filepath.ToSlash(a), "/"), strings.Split(filepath.ToSlash(b), "/"))
	})
	var s Snapshot
	for _, p := range paths[:min(len(paths), MaxTraces)] {
		fields, ok := latest(p)
		if !ok {
			continue
		}
		rel, err := filepath.Rel(directory, p)
		if err != nil {
			continue
		}
		s.Traces = append(s.Traces, Trace{File: truncate(filepath.ToSlash(rel)), Fields: fields})
	}
	return s
}

// latest is the kept fields of the last line of the file's tail that is a
// JSON object: an earlier line, or one cut by the tail, never counts.
func latest(path string) ([]Field, bool) {
	tail, err := readTail(path)
	if err != nil {
		return nil, false
	}
	lines := splitLines(tail)
	for i := len(lines) - 1; i >= 0; i-- {
		dec := json.NewDecoder(bytes.NewReader(lines[i]))
		dec.UseNumber()
		var row map[string]any
		if dec.Decode(&row) != nil || row == nil || dec.Decode(new(any)) != io.EOF {
			continue
		}
		return kept(row), true
	}
	return nil, false
}

func readTail(path string) ([]byte, error) {
	f, err := os.Open(path) //nolint:gosec // the trace the caller names
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, fmt.Errorf("seek %s: %w", path, err)
	}
	if _, err := f.Seek(max(0, size-TailBytes), io.SeekStart); err != nil {
		return nil, fmt.Errorf("seek %s: %w", path, err)
	}
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return raw, nil
}

// splitLines splits at \n, \r and \r\n, as Python's bytes.splitlines does.
func splitLines(raw []byte) [][]byte {
	var lines [][]byte
	for len(raw) > 0 {
		i := bytes.IndexAny(raw, "\r\n")
		if i < 0 {
			return append(lines, raw)
		}
		lines = append(lines, raw[:i])
		if raw[i] == '\r' && i+1 < len(raw) && raw[i+1] == '\n' {
			i++
		}
		raw = raw[i+1:]
	}
	return lines
}

func kept(row map[string]any) []Field {
	out := make([]Field, 0, len(Fields))
	for _, key := range Fields {
		var raw []byte
		switch v := row[key].(type) {
		case string:
			raw = quote(truncate(v))
		case json.Number:
			raw = []byte(v)
		case bool:
			raw, _ = json.Marshal(v)
		default:
			continue
		}
		out = append(out, Field{Key: key, Value: raw})
	}
	return out
}

func truncate(s string) string {
	if utf8.RuneCountInString(s) <= MaxRunes {
		return s
	}
	return string([]rune(s)[:MaxRunes])
}

// quote encodes s as Python's json.dumps does: every rune outside ASCII
// as a \u escape, a surrogate pair beyond the basic plane.
func quote(s string) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	var out bytes.Buffer
	for _, r := range strings.TrimSuffix(b.String(), "\n") {
		switch {
		case r < utf8.RuneSelf:
			out.WriteRune(r)
		case r > 0xFFFF:
			r -= 0x10000
			fmt.Fprintf(&out, `\u%04x\u%04x`, 0xD800+(r>>10), 0xDC00+(r&0x3FF))
		default:
			fmt.Fprintf(&out, `\u%04x`, r)
		}
	}
	return out.Bytes()
}

// MarshalJSON writes the snapshot with Python's json.dumps separators:
// {"traces": [{"file": ..., <fields>}], "phase": ...}.
func (s Snapshot) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteString(`{"traces": [`)
	for i, t := range s.Traces {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(`{"file": `)
		b.Write(quote(t.File))
		for _, f := range t.Fields {
			fmt.Fprintf(&b, `, %q: `, f.Key)
			b.Write(f.Value)
		}
		b.WriteString("}")
	}
	b.WriteString(`], "phase": `)
	b.Write(quote(s.Phase()))
	b.WriteString("}")
	return b.Bytes(), nil
}

// Line is the snapshot as Watch prints it.
func (s Snapshot) Line() string {
	raw, _ := s.MarshalJSON()
	return Prefix + string(raw) + "\n"
}

// Watch prints a snapshot of directory to out at once and then every
// interval until ctx is done, or only once when once is set.
func Watch(ctx context.Context, directory string, out io.Writer, interval time.Duration, once bool) error {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if _, err := io.WriteString(out, Take(directory).Line()); err != nil {
			return fmt.Errorf("print the acceptance progress: %w", err)
		}
		// select picks at random among its ready channels, so a tick that is due
		// when the context ends would otherwise print one line more.
		if once || ctx.Err() != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
