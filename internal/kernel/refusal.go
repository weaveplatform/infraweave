package kernel

import (
	"regexp"
	"strings"
	"unicode"
)

// refusalLimit bounds a service's message in a Refusal, in bytes, so a run's
// note keeps the words around it.
const refusalLimit = 500

// compactToken is a signed token, which a service may quote back.
var compactToken = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]{4,}\.[A-Za-z0-9_-]*`)

// Refusal is what a service answered a refused or failed request with: its
// error code and its own message, "<code>: <message>", or the one it gave.
// The message is one line without a final period, bounded, and holds no
// token; a code it starts with is not repeated.
func Refusal(code, message string) string {
	line := strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, message)), " ")
	line = compactToken.ReplaceAllString(line, "[token]")
	if len(line) > refusalLimit {
		line = strings.ToValidUTF8(line[:refusalLimit], "")
	}
	line = strings.TrimSuffix(line, ".")
	if code != "" {
		line = strings.TrimSpace(strings.TrimPrefix(line, code+":"))
	}
	switch {
	case code == "":
		return line
	case line == "" || line == code:
		return code
	}
	return code + ": " + line
}
