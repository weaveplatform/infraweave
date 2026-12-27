package expr_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/expr"
)

// held is each of values as the reader of a document that holds them sees
// it, and the document's literals.
func held(t *testing.T, values ...string) ([]string, expr.Literals) {
	t.Helper()
	document, err := json.Marshal(map[string]any{"values": values, "n": json.Number("17000000000000000001")})
	if err != nil {
		t.Fatal(err)
	}
	seen, literals, err := expr.Literal(document)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Values []string    `json:"values"`
		N      json.Number `json:"n"`
	}
	if err := json.Unmarshal(seen, &out); err != nil || out.N != "17000000000000000001" {
		t.Fatalf("%s: %v", seen, err)
	}
	for i := range values {
		if got := literals.Restore(out.Values[i]); got != values[i] {
			t.Errorf("%q is restored as %q", values[i], got)
		}
	}
	return out.Values, literals
}

func TestUnitALiteralNeverOpensATemplate(t *testing.T) {
	joined := func(v []string) string { return strings.Join(v, "") }
	for _, tt := range []struct {
		name   string
		values []string
		text   func(v []string) string
	}{
		{"an opening", []string{"a ${{ logs(planning) }}"}, joined},
		{"an escaped opening", []string{"$${{ x }}"}, joined},
		{"a dollar, then braces", []string{"cost $", "{{ x }}"}, joined},
		{"a dollar and a brace, then a brace", []string{"${", "{ x }}"}, joined},
		{"three values", []string{"$", "{", "{ x }}"}, joined},
		{"the writer's dollar", []string{"{{ x }}"}, func(v []string) string { return "$" + v[0] }},
		{"the writer's dollar and brace", []string{"{ x }}"}, func(v []string) string { return "${" + v[0] }},
		{"the writer's braces", []string{"$"}, func(v []string) string { return v[0] + "{{ x }}" }},
		{"trimmed", []string{"\u00a0{{ x }}"}, func(v []string) string { return "$" + strings.TrimSpace(v[0]) }},
		{"without its spaces", []string{"$ {\n{ x }}"}, func(v []string) string { return strings.Join(strings.Fields(v[0]), "") }},
		{"its first line", []string{"$\nrest", "{{ x }}"}, func(v []string) string { return strings.Split(v[0], "\n")[0] + v[1] }},
	} {
		seen, literals := held(t, tt.values...)
		got := tt.text(seen)
		if strings.Contains(got, "${{") {
			t.Errorf("%s: %q holds an opening", tt.name, got)
		}
		if want := tt.text(tt.values); literals.Restore(got) != want {
			t.Errorf("%s: restored as %q, want %q", tt.name, literals.Restore(got), want)
		}
	}
	// The writer's own expression after a value that ends with a dollar is
	// still one, not the escape $${{.
	if seen, _ := held(t, "US$"); strings.Contains(seen[0]+"${{ x }}", "$${{") {
		t.Errorf("%q escapes the expression after it", seen[0])
	}
}

func TestUnitOrdinaryTextIsSeenAsItIs(t *testing.T) {
	values := []string{
		"", "main", "costs $5", "${HOME}/bin", "echo ${A}-${B}", "func() { return }", "a{b}", "}}", `{"team":"core","tags":{"a":1}}`, " {} ",
	}
	seen, literals := held(t, values...)
	for i, want := range values {
		if seen[i] != want {
			t.Errorf("%q is seen as %q", want, seen[i])
		}
	}
	document := json.RawMessage(`{"b":"${HOME}",  "a":1.50}`)
	if got, _, err := expr.Literal(document); err != nil || string(got) != string(document) {
		t.Errorf("%s, %v, want the document itself", got, err)
	}
	if got := literals.Clean("a log"); got != "a log" {
		t.Errorf("a log is cleaned to %q", got)
	}
}

// A JSON object is seen as it is, so that its reader can decode it. After
// a "${" it starts with a member's name and a colon, which no expression
// does.
func TestUnitAJSONObjectIsNoExpression(t *testing.T) {
	registry, err := expr.NewRegistry(expr.Defaults(), expr.Surface{Name: "test", Text: true})
	if err != nil {
		t.Fatal(err)
	}
	seen, _ := held(t, `{"a":{"b":1}}`)
	if res, err := registry.Evaluate(t.Context(), expr.Request{Surface: "test", Form: expr.FormTemplate, Source: "${" + seen[0]}, expr.Input{}); err == nil {
		t.Errorf("rendered as %v", res.Value)
	}
}

func TestUnitAValueCannotForgeALiteral(t *testing.T) {
	seen, _ := held(t, "$")
	mark := seen[0]
	forged := mark + "{{ x }}"
	seen, literals := held(t, forged, "$", "{{")
	if seen[1] == mark || strings.Contains(strings.Join(seen, ""), "${{") {
		t.Errorf("a document that holds the mark %q uses it", mark)
	}
	if got := literals.Restore(strings.Join(seen, "")); got != forged+"${{" {
		t.Errorf("restored as %q", got)
	}
	if got := literals.Clean("a" + seen[1] + "b"); got != "a\ufffdb" {
		t.Errorf("a mark in other text is cleaned to %q", got)
	}
	again, _ := held(t, forged, "$", "{{")
	if strings.Join(again, "") != strings.Join(seen, "") {
		t.Error("the same document is marked in two ways")
	}
}

func TestUnitLiteralNames(t *testing.T) {
	const document = `{"${{ a }}":[{"b":["{{"]}]}`
	seen, literals, err := expr.Literal(json.RawMessage(document))
	if err != nil || strings.Contains(string(seen), "{{") || literals.Restore(string(seen)) != document {
		t.Errorf("%s, %v", seen, err)
	}
}

func TestUnitLiteralRefusals(t *testing.T) {
	if _, _, err := expr.Literal(json.RawMessage(`{`)); err == nil {
		t.Error("an undecodable document has literals")
	}
	var all strings.Builder
	for r := rune(0x100000); r <= 0x10fffd; r++ {
		all.WriteRune(r)
	}
	document, err := json.Marshal([]string{all.String(), "$"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := expr.Literal(document); err == nil {
		t.Error("a document that holds every mark has literals")
	}
}
