package expr

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// The marks are taken from the last private-use plane, whose characters no
// standard gives a meaning.
const (
	firstMark = 0x100000
	lastMark  = 0x10fffd
)

var errMarks = errors.New("expr: the document leaves no character free to mark its text with")

// Literals are the two characters that stand for a "$" and a "{" of a
// document whose reader writes templates.
type Literals struct{ dollar, brace rune }

// Literal is document for a reader that writes templates from what it reads,
// such as a notification policy: however the reader joins, trims or splits
// the document's strings, their text never opens a template, so only the
// reader's own expressions are evaluated.
//
// A character that could take part in an opening is replaced by a mark: a
// "$" that ends a string or a line, and a "{" that starts or ends a string or
// is next to another, spaces aside. Every other string is seen as it is, and
// so is the first "{" of a string that is a JSON object, for its reader to
// decode: a member's name and a colon start no expression. A mark is a single
// character, which no substring can split, and one that occurs nowhere in
// document, so the document cannot contain one. The same document always has
// the same marks.
//
// Restore gives the reader's text its characters back once its templates
// are rendered.
func Literal(document json.RawMessage) (json.RawMessage, Literals, error) {
	decoder := json.NewDecoder(bytes.NewReader(document))
	decoder.UseNumber()
	var root any
	if err := decoder.Decode(&root); err != nil {
		return nil, Literals{}, fmt.Errorf("expr: decode the document to mark: %w", err)
	}
	held := map[rune]bool{}
	mapText(root, func(text string) string {
		for _, r := range text {
			if r >= firstMark {
				held[r] = true
			}
		}
		return text
	})
	l := Literals{dollar: firstMark, brace: firstMark + 1}
	for ; held[l.dollar] || held[l.brace]; l.dollar, l.brace = l.dollar+2, l.brace+2 {
		if l.brace+2 > lastMark {
			return nil, Literals{}, errMarks
		}
	}
	marked := false
	root = mapText(root, func(text string) string {
		out := l.mark(text)
		marked = marked || out != text
		return out
	})
	if !marked {
		return document, l, nil
	}
	out, err := json.Marshal(root)
	if err != nil {
		return nil, Literals{}, fmt.Errorf("expr: encode the marked document: %w", err)
	}
	return out, l, nil
}

// mapText replaces each string of value, names included, at any depth.
func mapText(value any, replace func(string) string) any {
	switch v := value.(type) {
	case string:
		return replace(v)
	case []any:
		for i := range v {
			v[i] = mapText(v[i], replace)
		}
	case map[string]any:
		out := make(map[string]any, len(v))
		for name, member := range v {
			out[replace(name)] = mapText(member, replace)
		}
		return out
	}
	return value
}

// mark is text with its characters that could take part in an opening
// replaced.
func (l Literals) mark(text string) string {
	if !strings.ContainsAny(text, "${") {
		return text
	}
	runes := []rune(text)
	// shown are the places of the characters that are not spaces.
	shown := make([]int, 0, len(runes))
	for i, r := range runes {
		if !unicode.IsSpace(r) {
			shown = append(shown, i)
		}
	}
	object := strings.HasPrefix(strings.TrimSpace(text), "{") && json.Valid([]byte(text))
	// Reading the original while writing the marks keeps a run of braces
	// adjacent to each other.
	out := []rune(text)
	for n, i := range shown {
		first, last := n == 0, n == len(shown)-1
		switch runes[i] {
		case '$':
			if last || strings.ContainsRune(string(runes[i+1:shown[n+1]]), '\n') {
				out[i] = l.dollar
			}
		case '{':
			if first && !object || last || !first && runes[shown[n-1]] == '{' || !last && runes[shown[n+1]] == '{' {
				out[i] = l.brace
			}
		}
	}
	return string(out)
}

// Restore is text with each mark replaced by the character it stands for.
func (l Literals) Restore(text string) string {
	return strings.NewReplacer(string(l.dollar), "$", string(l.brace), "{").Replace(text)
}

// Clean is text from another source than the document, such as a log, made
// safe to join with marked text: Restore changes nothing in it.
func (l Literals) Clean(text string) string {
	return strings.NewReplacer(string(l.dollar), string(unicode.ReplacementChar), string(l.brace), string(unicode.ReplacementChar)).Replace(text)
}
