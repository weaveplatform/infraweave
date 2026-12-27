package calling

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// redacted stands for a secret.
const redacted = "[redacted]"

// minCredential is the shortest text after a scheme's name, as in "Bearer
// abc", that is taken for a secret of its own.
const minCredential = 8

// redactor finds an endpoint's secrets in text, in the forms an endpoint
// that quotes its request may give them.
type redactor struct {
	forms   []string
	longest int
}

func redactorOf(ep Endpoint) redactor {
	var out redactor
	add := func(secret string) {
		for _, text := range []string{secret, strings.TrimSpace(secret)} {
			for _, form := range forms(text) {
				if form != "" && !slices.Contains(out.forms, form) {
					out.forms, out.longest = append(out.forms, form), max(out.longest, len(form))
				}
			}
		}
	}
	if ep.Secret != nil {
		add(string(ep.Secret.Reveal()))
	}
	for _, h := range ep.Headers {
		value := string(h.Value.Reveal())
		add(value)
		if _, credential, ok := strings.Cut(value, " "); ok && len(credential) >= minCredential {
			add(credential)
		}
	}
	if u, err := url.Parse(ep.URL); err == nil && u.User != nil {
		if password, ok := u.User.Password(); ok {
			add(password)
			add(base64.StdEncoding.EncodeToString([]byte(u.User.Username() + ":" + password)))
		}
	}
	return out
}

// forms are text as it is, as JSON writes it with and without its optional
// escapes, and as a URL writes it.
func forms(text string) []string {
	var plain strings.Builder
	encoder := json.NewEncoder(&plain)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(text) // a string always encodes
	quoted := strings.Trim(strings.TrimSpace(plain.String()), "\n")
	quoted = quoted[1 : len(quoted)-1]
	html, _ := json.Marshal(text) //nolint:errchkjson // as above
	ascii := strconv.QuoteToASCII(text)
	ascii = ascii[1 : len(ascii)-1]
	return []string{
		text, quoted, string(html[1 : len(html)-1]), ascii, strings.ReplaceAll(quoted, "/", `\/`), strings.ReplaceAll(ascii, "/", `\/`),
		url.QueryEscape(text), url.PathEscape(text),
	}
}

func (r redactor) text(text string) string { return string(r.hide([]byte(text), len(text))) }

// cut is body's first maxKept bytes without a secret. A body that goes on
// must hold r.longest bytes more, or a secret at the cut is not recognised.
func (r redactor) cut(body []byte) []byte {
	out := r.hide(body, maxKept)
	return out[:min(len(out), maxKept)]
}

// hide replaces each secret that starts in the first end bytes of body and
// leaves out the rest. Secrets that overlap are replaced as one.
func (r redactor) hide(body []byte, end int) []byte {
	end = min(end, len(body))
	hidden := make([]bool, len(body))
	text := string(body)
	for _, form := range r.forms {
		for from := 0; from < end; {
			at := strings.Index(text[from:], form)
			if at < 0 || from+at >= end {
				break
			}
			from += at
			for i := from; i < from+len(form); i++ {
				hidden[i] = true
			}
			from++
		}
	}
	out := make([]byte, 0, end)
	for i := range end {
		switch {
		case !hidden[i]:
			out = append(out, body[i])
		case i == 0 || !hidden[i-1]:
			out = append(out, redacted...)
		}
	}
	return out
}
