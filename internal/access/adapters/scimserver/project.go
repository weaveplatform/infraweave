package scimserver

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"strings"

	scimerrors "github.com/elimity-com/scim/errors"
)

// The query parameters, and the search request's members, that narrow the
// attributes an answer's resources carry.
//
// ref: RFC 7644 § 3.4.2.5; RFC 7644 § 3.9
const (
	paramAttributes = "attributes"
	paramExcluded   = "excludedAttributes"
)

// projected serves next, narrowing the resources of its answers to the
// attributes the request names, which the library does not: those of
// attributes, along with id and schemas, which every answer carries, or all
// but those of excludedAttributes, which never removes id or schemas. A
// GET and every write name them in the query, a POST /.search in its
// body too; a request naming both is 400 invalidSyntax, as the two are
// mutually exclusive. A name is an attribute, a sub-attribute as
// attr.sub, either under its schema URI, or an extension's URI alone, each
// compared ignoring case. An answer that is no resource or list of
// resources, such as an error, passes unchanged.
//
// ref: RFC 7644 § 3.4.2.5; RFC 7644 § 3.9
func projected(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		include, exclude := names(r, paramAttributes), names(r, paramExcluded)
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/.search") && r.Body != nil {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			var search map[string]any
			_ = json.Unmarshal(body, &search)
			include = append(include, listed(search[paramAttributes])...)
			exclude = append(exclude, listed(search[paramExcluded])...)
		}
		switch {
		case len(include) == 0 && len(exclude) == 0:
			next.ServeHTTP(w, r)
			return
		case len(include) > 0 && len(exclude) > 0:
			e := scimerrors.ScimErrorInvalidSyntax
			e.Detail = "attributes and excludedAttributes are mutually exclusive."
			Write(w, e)
			return
		}
		rec := &buffered{header: w.Header(), code: http.StatusOK}
		next.ServeHTTP(rec, r)
		body := rec.body.Bytes()
		var answer map[string]any
		if rec.code < http.StatusMultipleChoices && json.Unmarshal(body, &answer) == nil {
			project := func(res map[string]any) map[string]any { return withOnly(res, include) }
			if len(exclude) > 0 {
				project = func(res map[string]any) map[string]any { return without(res, exclude) }
			}
			if resources, ok := answer["Resources"].([]any); ok {
				for i, res := range resources {
					if m, ok := res.(map[string]any); ok {
						resources[i] = project(m)
					}
				}
			} else if _, ok := answer["id"]; ok {
				answer = project(answer)
			}
			body, _ = json.Marshal(answer) //nolint:errchkjson // decoded JSON always marshals
		}
		w.Header().Del("Content-Length")
		w.WriteHeader(rec.code)
		_, _ = w.Write(body)
	})
}

// names are the attribute names of the query parameter param, which
// separates them with commas.
func names(r *http.Request, param string) []string {
	var out []string
	for _, v := range r.URL.Query()[param] {
		for n := range strings.SplitSeq(v, ",") {
			if n = strings.TrimSpace(n); n != "" {
				out = append(out, n)
			}
		}
	}
	return out
}

// listed are the strings of v, a search request's list of names.
func listed(v any) []string {
	list, _ := v.([]any)
	out := make([]string, 0, len(list))
	for _, n := range list {
		if s, ok := n.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

// always are the members every projection keeps.
var always = []string{"id", "schemas"}

// withOnly is res narrowed to the attributes include names and always.
func withOnly(res map[string]any, include []string) map[string]any {
	out := map[string]any{}
	for _, k := range always {
		if v, ok := res[k]; ok {
			out[k] = v
		}
	}
	for _, n := range include {
		key, sub, ok := locate(res, n)
		switch {
		case !ok:
		case sub == "":
			out[key] = res[key]
		default:
			if v, ok := pick(res[key], sub); ok {
				out[key] = merge(out[key], v)
			}
		}
	}
	return out
}

// without is res less the attributes exclude names, which never include
// always's.
func without(res map[string]any, exclude []string) map[string]any {
	out := maps.Clone(res)
	for _, n := range exclude {
		key, sub, ok := locate(out, n)
		switch {
		case !ok:
		case sub == "":
			if !isAlways(key) {
				delete(out, key)
			}
		default:
			out[key] = drop(out[key], sub)
		}
	}
	return out
}

func isAlways(key string) bool {
	for _, k := range always {
		if strings.EqualFold(k, key) {
			return true
		}
	}
	return false
}

// locate is the member of res name selects and the sub-attribute it
// names within it, if any. name is the member itself, such as an
// extension's URI, or, after the core schema URI of res when it carries
// one, attr or attr.sub; an extension's attribute is its URI:attr.
func locate(res map[string]any, name string) (key, sub string, ok bool) {
	if key, ok = find(res, name); ok {
		return key, "", true
	}
	for _, uri := range []string{schemaUser, schemaGroup} {
		if len(name) > len(uri) && strings.EqualFold(name[:len(uri)+1], uri+":") {
			name = name[len(uri)+1:]
		}
	}
	if i := strings.LastIndex(name, ":"); i >= 0 {
		key, ok = find(res, name[:i])
		sub, _, _ = strings.Cut(name[i+1:], ".")
		return key, sub, ok
	}
	attr, sub, _ := strings.Cut(name, ".")
	key, ok = find(res, attr)
	return key, sub, ok
}

// find is the key of m equal to name ignoring case.
func find(m map[string]any, name string) (string, bool) {
	for k := range m {
		if strings.EqualFold(k, name) {
			return k, true
		}
	}
	return "", false
}

// pick is v narrowed to its sub-attribute sub: a complex value's, or each
// value's of a multi-valued one.
func pick(v any, sub string) (any, bool) {
	switch t := v.(type) {
	case map[string]any:
		k, ok := find(t, sub)
		if !ok {
			return nil, false
		}
		return map[string]any{k: t[k]}, true
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			m, _ := e.(map[string]any)
			out[i] = map[string]any{}
			if k, ok := find(m, sub); ok {
				out[i] = map[string]any{k: m[k]}
			}
		}
		return out, true
	}
	return nil, false
}

// merge is src's members added to dst's, value by value for a
// multi-valued attribute, for two sub-attributes of one attribute.
func merge(dst, src any) any {
	switch s := src.(type) {
	case map[string]any:
		if d, ok := dst.(map[string]any); ok {
			maps.Copy(d, s)
			return d
		}
	case []any:
		if d, ok := dst.([]any); ok && len(d) == len(s) {
			for i := range s {
				d[i] = merge(d[i], s[i])
			}
			return d
		}
	}
	return src
}

// drop is v less its sub-attribute sub: a complex value's, or each
// value's of a multi-valued one.
func drop(v any, sub string) any {
	switch t := v.(type) {
	case map[string]any:
		out := maps.Clone(t)
		if k, ok := find(out, sub); ok {
			delete(out, k)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = drop(e, sub)
		}
		return out
	}
	return v
}
