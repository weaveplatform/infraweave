package scim

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
)

// Normalise rewrites a SCIM request body in the shapes Entra ID sends as
// the standard ones, so schema validation reads them: each PATCH
// operation's op in lower case ("Replace" is replace), and active given as
// the string "True" or "False", in any case, as the boolean, whether it is
// a body's attribute, a PATCH operation's value at the path active, or a
// member of a path-less PATCH operation's value. Anything else, and a body
// that is not a JSON object, is left as it was.
//
// ref: decision 0006 § "Human login"
func Normalise(body []byte) []byte {
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	var doc map[string]any
	if err := d.Decode(&doc); err != nil {
		return body
	}
	changed := activeBoolean(doc)
	for k, v := range doc {
		if !strings.EqualFold(k, "Operations") {
			continue
		}
		ops, _ := v.([]any)
		for _, raw := range ops {
			op, ok := raw.(map[string]any)
			if ok && normaliseOperation(op) {
				changed = true
			}
		}
	}
	if !changed {
		return body
	}
	out, err := json.Marshal(doc)
	if err != nil {
		return body
	}
	return out
}

// normaliseOperation rewrites one PATCH operation and reports whether it
// changed it.
func normaliseOperation(op map[string]any) bool {
	changed := false
	var path string
	for k, v := range op {
		switch strings.ToLower(k) {
		case "op":
			if s, ok := v.(string); ok && s != strings.ToLower(s) {
				op[k], changed = strings.ToLower(s), true
			}
		case "path":
			path, _ = v.(string)
		}
	}
	for k, v := range op {
		if strings.ToLower(k) != "value" {
			continue
		}
		switch {
		case strings.EqualFold(path, "active"):
			if b, ok := stringBoolean(v); ok {
				op[k], changed = b, true
			}
		case path == "":
			if m, ok := v.(map[string]any); ok && activeBoolean(m) {
				changed = true
			}
		}
	}
	return changed
}

// activeBoolean rewrites m's active member, in any case, from a string
// boolean to the boolean, and reports whether it did.
func activeBoolean(m map[string]any) bool {
	for k, v := range m {
		if !strings.EqualFold(k, "active") {
			continue
		}
		if b, ok := stringBoolean(v); ok {
			m[k] = b
			return true
		}
	}
	return false
}

// stringBoolean is v, the string "true" or "false" in any case, as a
// boolean.
func stringBoolean(v any) (bool, bool) {
	s, ok := v.(string)
	if !ok {
		return false, false
	}
	switch strings.ToLower(s) {
	case "true":
		return true, true
	case "false":
		return false, true
	}
	return false, false
}

// FilterOf reads attr eq value for a resource whose filterable attributes
// are allowed, the ones Filter names; any other attribute is
// ErrInvalidFilter.
func FilterOf(attr, value string, allowed ...string) (Filter, error) {
	for _, a := range allowed {
		if strings.EqualFold(attr, a) {
			return Filter{Attr: a, Value: value}, nil
		}
	}
	return Filter{}, fmt.Errorf("%w: %s is not filterable", ErrInvalidFilter, attr)
}
