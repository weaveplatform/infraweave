package evidence

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
)

// Redacted are the identifier keys that name a cloud account; their values
// never reach published evidence. The list matches cloudlab.py's REDACTED.
var Redacted = []string{"account_id", "tenant_id", "subscription_id", "project_id", "project_number"}

// PrivateKeyBlock matches a PEM private key of any type, across lines.
var PrivateKeyBlock = regexp.MustCompile(`(?s)-----BEGIN [^-]*PRIVATE KEY-----.*?-----END [^-]*PRIVATE KEY-----`)

// PrivateKeyMarker is the replacement of a private key block in progress
// lines and Terraform logs.
const PrivateKeyMarker = "[redacted private key]"

type replacement struct{ value, with string }

// Redactor replaces the values a suite run must never publish: the account
// identifiers of its clouds and the secrets it was handed. The zero value
// redacts nothing. It is not safe for concurrent changes; a run sets it up
// before it publishes or prints anything.
type Redactor struct {
	replacements []replacement
}

// Identifiers adds the Redacted values of one cloud's identifiers, each
// replaced by its key in brackets: 123456789012 reads [account_id].
func (r *Redactor) Identifiers(identifiers map[string]string) {
	for _, key := range Redacted {
		if v := identifiers[key]; v != "" {
			r.replacements = append(r.replacements, replacement{v, "[" + key + "]"})
		}
	}
}

// Secret adds secret in the three forms a log can carry it, as written, as
// a JSON string's contents and base64-encoded, each replaced by with.
func (r *Redactor) Secret(secret, with string) {
	if secret == "" {
		return
	}
	var quoted bytes.Buffer
	enc := json.NewEncoder(&quoted)
	enc.SetEscapeHTML(false)
	// A string always encodes.
	_ = enc.Encode(secret)
	escaped := strings.TrimSuffix(quoted.String(), "\n")
	escaped = escaped[1 : len(escaped)-1]
	for _, form := range []string{secret, escaped, base64.StdEncoding.EncodeToString([]byte(secret))} {
		r.replacements = append(r.replacements, replacement{form, with})
	}
}

// Redact returns text with every identifier and secret replaced, in the
// order they were added, as cloudlab.py's redact does.
func (r *Redactor) Redact(text string) string {
	if r == nil {
		return text
	}
	for _, rep := range r.replacements {
		text = strings.ReplaceAll(text, rep.value, rep.with)
	}
	return text
}

// RedactJSON renders value as JSON indented by two spaces, as json.dumps
// with indent=2 does, and redacts it.
func (r *Redactor) RedactJSON(value any) (string, error) {
	raw, err := marshal(value)
	if err != nil {
		return "", err
	}
	return r.Redact(strings.TrimSuffix(string(raw), "\n")), nil
}

// Scrub removes private key blocks from text, then redacts it: what a
// progress line or a group may print.
func (r *Redactor) Scrub(text string) string {
	return r.Redact(PrivateKeyBlock.ReplaceAllLiteralString(text, PrivateKeyMarker))
}

// marshal renders value as cloudlab.py's write_json does: two-space indent,
// no HTML escaping and a final newline.
func marshal(value any) ([]byte, error) {
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(value); err != nil {
		return nil, fmt.Errorf("encode: %w", err)
	}
	return out.Bytes(), nil
}

// ScrubError returns err with its message scrubbed. errors.Is and errors.As
// still reach err, whose own message is not scrubbed.
func (r *Redactor) ScrubError(err error) error {
	if err == nil {
		return nil
	}
	return &scrubbedError{err: err, text: r.Scrub(err.Error())}
}

type scrubbedError struct {
	err  error
	text string
}

func (e *scrubbedError) Error() string { return e.text }
func (e *scrubbedError) Unwrap() error { return e.err }
