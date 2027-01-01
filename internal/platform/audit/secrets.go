package audit

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
)

// ErrSecretKey reports an entry whose body holds a secret before
// SetSecretKey was called.
var ErrSecretKey = errors.New("audit entry holds a secret and no key to hash it")

// secretField is where a request holds a secret: property names from the
// body down, with * for every item of a list or value of a map. element
// marks the value of a configuration element, which is a secret only when
// the element's own writeOnly is true.
type secretField struct {
	path    []string
	element bool
}

// each stands for every item of a list or value of a map in a path.
const each = "*"

var secretKey atomic.Pointer[[]byte]

// SetSecretKey sets the key secrets are hashed under, for the process.
func SetSecretKey(key []byte) {
	k := bytes.Clone(key)
	secretKey.Store(&k)
}

// sanitize is body with each secret of action's request replaced by its
// hash, {"SecretSHA": "<hex HMAC-SHA256>"}, which tells two values apart
// without giving either away. A body without any is returned as it is.
//
// ref: decision 0015 § "Audit trail"
func sanitize(action string, body json.RawMessage) (json.RawMessage, error) {
	fields := secretFields[action]
	if len(fields) == 0 || len(body) == 0 {
		return body, nil
	}
	// UseNumber keeps a number as it was written.
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, fmt.Errorf("%w: body of %s: %w", ErrEntry, action, err)
	}
	h := hasher{}
	for _, f := range fields {
		h.hash(v, f.path, f.element)
	}
	switch {
	case h.err != nil:
		return nil, h.err
	case !h.changed:
		return body, nil
	}
	out, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("encode the body of %s: %w", action, err)
	}
	return out, nil
}

type hasher struct {
	changed bool
	err     error
}

func (h *hasher) hash(v any, path []string, element bool) {
	name, last := path[0], len(path) == 1
	switch v := v.(type) {
	case []any:
		for i := range v {
			if name == each && last {
				v[i] = h.sum(v[i])
			} else if name == each {
				h.hash(v[i], path[1:], element)
			}
		}
	case map[string]any:
		for k := range v {
			switch {
			case name != each && name != k, last && element && v["writeOnly"] != true:
			case last:
				v[k] = h.sum(v[k])
			default:
				h.hash(v[k], path[1:], element)
			}
		}
	}
}

// sum is v's replacement; null, which is no value, stays.
func (h *hasher) sum(v any) any {
	if v == nil {
		return nil
	}
	key := secretKey.Load()
	if key == nil {
		h.err = ErrSecretKey
		return nil
	}
	text, ok := v.(string)
	if !ok {
		b, err := json.Marshal(v)
		if err != nil {
			h.err = fmt.Errorf("hash a secret: %w", err)
			return nil
		}
		text = string(b)
	}
	m := hmac.New(sha256.New, *key)
	m.Write([]byte(text))
	h.changed = true
	return map[string]any{"SecretSHA": hex.EncodeToString(m.Sum(nil))}
}
