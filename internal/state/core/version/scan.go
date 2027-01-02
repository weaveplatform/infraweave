package version

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// ErrState reports a body that is neither OpenTofu's client-encrypted
// envelope nor a plain state with version, serial and lineage.
var ErrState = errors.New("state: the body is not a state")

// meta is what a state body says of itself: its optional serial and
// lineage, and whether encrypted_data and encryption_version identify
// OpenTofu's client-encrypted envelope. Version is the format version a
// plain state names when it is a whole number; an envelope ignores it.
type meta struct {
	Serial    *int64
	Lineage   *string
	Encrypted bool
	version   *int64
}

// Importable reports whether a state an import reads is one infraweave
// takes: a plain state of format version 4, the one Terraform and
// OpenTofu write, or OpenTofu's client-encrypted envelope.
//
// ref: decision 0010 § "Upload, import and download URLs"
func (m meta) Importable() bool {
	return m.Encrypted || m.version != nil && *m.version == 4
}

// scanner scans a body for its meta as the body streams to its object,
// through a pipe, so the body is read once and never held whole.
type scanner struct {
	io.Reader
	pw   *io.PipeWriter
	done chan scanned
}

type scanned struct {
	m   meta
	err error
}

func NewScanner(body io.Reader) *scanner {
	pr, pw := io.Pipe()
	s := &scanner{Reader: io.TeeReader(body, pw), pw: pw, done: make(chan scanned, 1)}
	go func() {
		m, err := scan(pr)
		// The body streams on past a scan that ends early.
		_, _ = io.Copy(io.Discard, pr)
		s.done <- scanned{m, err}
	}()
	return s
}

// Result ends the scan once the body has streamed, or has failed with
// err, and answers what the scan found.
func (s *scanner) Result(err error) (meta, error) {
	s.pw.CloseWithError(err)
	r := <-s.done
	return r.m, r.err
}

// scan reads a body's top-level object through to its end, keeping its
// metadata and identifying OpenTofu's encrypted envelope by its members.
func scan(r io.Reader) (meta, error) {
	dec := json.NewDecoder(r)
	dec.UseNumber()
	if err := open(dec); err != nil {
		return meta{}, err
	}
	var (
		m                    meta
		version, data, label bool
	)
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return meta{}, notState(err)
		}
		switch k {
		case "serial":
			m.Serial, err = serial(dec)
		case "lineage":
			m.Lineage, err = lineage(dec)
		case "version":
			version = true
			m.version, err = number(dec)
		case "encrypted_data":
			data = true
			err = skip(dec)
		case "encryption_version":
			label = true
			err = skip(dec)
		default:
			err = skip(dec)
		}
		if err != nil {
			return meta{}, notState(err)
		}
	}
	if _, err := dec.Token(); err != nil {
		return meta{}, notState(err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return meta{}, fmt.Errorf("%w: data after the object", ErrState)
	}
	switch {
	case data && label:
		m.Encrypted, m.version = true, nil
	case m.Serial == nil || m.Lineage == nil || !version:
		return meta{}, fmt.Errorf("%w: a plain state has version, serial and lineage", ErrState)
	}
	return m, nil
}

// open reads the brace that opens a body's top-level object.
func open(dec *json.Decoder) error {
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return fmt.Errorf("%w: not a JSON object", ErrState)
	}
	return nil
}

func notState(err error) error {
	if errors.Is(err, ErrState) {
		return err
	}
	return fmt.Errorf("%w: %w", ErrState, err)
}

// skip reads past the value dec is at, one token at a time, so a member
// of any size streams past without being held.
func skip(dec *json.Decoder) error {
	t, err := dec.Token()
	if err != nil {
		return err //nolint:wrapcheck // the decoder names the offset
	}
	return past(dec, t)
}

// past reads past the rest of the value whose first token is t.
func past(dec *json.Decoder, t json.Token) error {
	depth := 0
	for {
		switch t {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
		if depth == 0 {
			return nil
		}
		var err error
		if t, err = dec.Token(); err != nil {
			return err //nolint:wrapcheck // the decoder names the offset
		}
	}
}

// number reads the value dec is at, answering it when it is a whole
// number and nil for any other value, which it reads past: a write takes
// a state whatever its version says, so only an import's check reads it.
func number(dec *json.Decoder) (*int64, error) {
	t, err := dec.Token()
	if err != nil {
		return nil, err //nolint:wrapcheck // the decoder names the offset
	}
	if n, ok := t.(json.Number); ok {
		if i, err := n.Int64(); err == nil {
			return &i, nil
		}
	}
	return nil, past(dec, t)
}

func serial(dec *json.Decoder) (*int64, error) {
	t, err := dec.Token()
	if err != nil {
		return nil, err //nolint:wrapcheck // the decoder names the offset
	}
	n, ok := t.(json.Number)
	if !ok {
		return nil, fmt.Errorf("%w: serial is not a number", ErrState)
	}
	i, err := n.Int64()
	if err != nil || i < 0 {
		return nil, fmt.Errorf("%w: serial %s is not a whole number", ErrState, n)
	}
	return &i, nil
}

func lineage(dec *json.Decoder) (*string, error) {
	t, err := dec.Token()
	if err != nil {
		return nil, err //nolint:wrapcheck // the decoder names the offset
	}
	s, ok := t.(string)
	if !ok {
		return nil, fmt.Errorf("%w: lineage is not a string", ErrState)
	}
	return &s, nil
}
