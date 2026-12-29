package teams

import (
	"encoding/json"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// units is the size of v's JSON in UTF-16 code units.
func units(v any) int {
	raw, _ := json.Marshal(v) //nolint:errchkjson // the types of a message always encode
	n := 0
	for _, r := range string(raw) {
		n += utf16.RuneLen(r)
	}
	return n
}

const ellipsis = "…"

// cut is the start of s whose JSON fits in room code units, with an ellipsis. It
// does not end within a character reference of Escape's.
func cut(s string, room int) string {
	room -= units(ellipsis)
	n := 0
	for i, r := range s {
		if n += units(string(r)) - 2; n > room {
			s = s[:i]
			break
		}
	}
	if i := strings.LastIndexByte(s, '&'); i >= 0 && len(s)-i < len("&#124;") && !strings.Contains(s[i:], ";") {
		s = s[:i]
	}
	return s + ellipsis
}

// clipped is how long a notification is at most, in characters.
const clipped = 200

// clip is the start of s, for a notification.
func clip(s string) string {
	first, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	if utf8.RuneCountInString(first) > clipped {
		first = string([]rune(first)[:clipped]) + ellipsis
	}
	return first
}

// reference is c as a character reference, which can't start or end anything
// in Markdown and is shown as c.
//
// ref: https://spec.commonmark.org/0.31.2/#entity-and-numeric-character-references
func reference(c byte) string { return "&#" + strconv.Itoa(int(c)) + ";" }

var marks = strings.NewReplacer(
	"&", "&amp;", "<", "&lt;", ">", "&gt;", "\\", reference('\\'), "`", reference('`'), "*", reference('*'), "_", reference('_'), "~", reference('~'),
	"[", reference('['), "]", reference(']'), "(", reference('('), ")", reference(')'), "#", reference('#'), "|", reference('|'), "$", reference('$'),
)

// Escape implements posting.Chat. What it answers is plain text within
// extended Markdown, also at the start of a line, where a digit, a dash or a
// space could begin a list, a rule or a block of code.
func (*Chat) Escape(text string) string {
	lines := strings.Split(text, "\n")
	for i, one := range lines {
		start := ""
		if one != "" && strings.IndexByte("-+= \t0123456789", one[0]) >= 0 {
			start, one = reference(one[0]), one[1:]
		}
		lines[i] = start + marks.Replace(one)
	}
	return strings.Join(lines, "\n")
}
