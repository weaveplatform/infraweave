package evidence

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// Redacted are the identifier keys that name a cloud account; their values,
// and those of a key that ends in one after an underscore, such as
// integration_project_id, never reach published evidence.
var Redacted = []string{"account_id", "tenant_id", "subscription_id", "project_id", "project_number"}

// PrivateKeyBlock matches a PEM private key of any type, across lines.
var PrivateKeyBlock = regexp.MustCompile(`(?s)-----BEGIN [^-]*PRIVATE KEY-----.*?-----END [^-]*PRIVATE KEY-----`)

// PrivateKeyMarker is the replacement of a private key block in progress
// lines and Terraform logs.
const PrivateKeyMarker = "[redacted private key]"

type replacement struct{ value, with string }

// pattern is a form of value, found by its shape, replaced by with, in which
// $1 and the like name the form's groups.
type pattern struct {
	re   *regexp.Regexp
	with string
}

// Redactor replaces the values a capability profile run must never
// publish: the account
// identifiers of its clouds and the secrets it was handed. The zero value
// redacts nothing. It is not safe for concurrent changes; a run sets it up
// before it publishes or prints anything.
type Redactor struct {
	replacements []replacement
	patterns     []pattern
}

// Identifiers adds the Redacted values of one cloud's identifiers, each,
// whole or cut short, replaced by its key in brackets: 123456789012 reads
// [account_id], and 1234567... reads [account_id]...
func (r *Redactor) Identifiers(identifiers map[string]string) {
	for _, key := range namesAccount(identifiers) {
		if v := identifiers[key]; v != "" {
			r.replacements = append(r.replacements, replacement{v, "[" + key + "]"})
			r.Pattern(Truncated(v), "["+key+"]$3")
		}
	}
}

// namesAccount are the keys of identifiers that name an account: Redacted's
// own, then those that end in one, so a value under both reads as the first.
func namesAccount(identifiers map[string]string) []string {
	keys := slices.Clone(Redacted)
	for _, key := range slices.Sorted(maps.Keys(identifiers)) {
		if slices.ContainsFunc(Redacted, func(r string) bool { return strings.HasSuffix(key, "_"+r) }) {
			keys = append(keys, key)
		}
	}
	return keys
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

// Pattern adds a form to replace by its shape: a value the redactor was never
// handed, such as an e-mail address a provider's error quotes. with may name
// re's groups as $1. Patterns apply after every value, in the order added.
func (r *Redactor) Pattern(re *regexp.Regexp, with string) {
	r.patterns = append(r.patterns, pattern{re, with})
}

// Redact returns text with every identifier and secret replaced, in the
// order they were added, and then every pattern.
func (r *Redactor) Redact(text string) string {
	if r == nil {
		return text
	}
	for _, rep := range r.replacements {
		text = strings.ReplaceAll(text, rep.value, rep.with)
	}
	for _, p := range r.patterns {
		text = p.re.ReplaceAllString(text, p.with)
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

// marshal renders value with a two-space indent, no HTML escaping and a
// final newline.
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
