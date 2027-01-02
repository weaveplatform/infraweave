package specref

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	refgen "github.com/weaveplatform/infraweave/test/specref"
)

// GapKind is what a reference operation's served match lacks.
type GapKind string

// Parity compares four kinds of member besides the operation itself. A
// field or a value is named by its reference schema, Type.member; an unset
// field by its served one, since that is the type product code builds.
const (
	GapOperation     GapKind = "operation"
	GapRequestField  GapKind = "request field"
	GapResponseField GapKind = "response field"
	GapEnumValue     GapKind = "enum value"
	GapUnsetField    GapKind = "unset response field"
)

// Gap is one thing the reference has that infraweave does not serve.
type Gap struct {
	Kind GapKind
	Name string
	// Retired says the reference's snapshot marks the member deprecated or
	// disabled.
	Retired bool
	// Value is the only literal product code gives an unset field, or ""
	// when it gives none.
	Value string
	// Operations are reference operationIds the gap occurs in, sorted.
	Operations []string
}

func (g Gap) key() string { return string(g.Kind) + " " + g.Name }

// spec is a decoded OpenAPI document, its schemas resolved on demand.
type spec struct {
	paths      map[string]ymap
	components map[string]map[string]ymap
	shapes     map[string]*shape
	// graph is the GraphQL schema a Deploy reference projects, or nil.
	graph *refgen.Schema
}

// shape is a schema with its references, allOf and array items resolved.
type shape struct {
	name     string // the component's name, or "" for an inline schema
	props    map[string]ymap
	enum     []string
	variants []ymap
	values   ymap // a map's value schema
	// moved maps a field the schema leaves out to what answers it: an
	// operation, by its operationId or its route, or a field beside it.
	moved map[string]string
}

// movedField is the reason the served document gives in omittedMembers for
// a field that takes arguments and is answered elsewhere.
var movedField = regexp.MustCompile(`^(?:.*; (\w+) serves it|served by ([A-Z]+ /\S+))$`)

// omittedMembers is the reference extension that names the fields of a type
// its projection leaves out, and why; servedElsewhere opens the reason of
// one that has its own route, which parity compares as an operation.
const (
	omittedMembers  = "x-graphql-omitted"
	servedElsewhere = "served by "
)

// disabledMember opens the description of an enum value Spacelift no longer
// accepts, which GraphQL's deprecation does not mark.
const disabledMember = "Disabled."

func (s *spec) component(ref string) (kind, name string, at ymap) {
	kind, name, _ = strings.Cut(strings.TrimPrefix(ref, componentsPrefix), "/")
	return kind, name, s.components[kind][name]
}

// deref follows node's reference, if it is one.
func (s *spec) deref(node any) ymap {
	m, _ := node.(ymap)
	for {
		ref, ok := m["$ref"].(string)
		if !ok {
			return m
		}
		_, _, m = s.component(ref)
	}
}

// shape resolves a schema. A component is resolved once, so a schema that
// holds itself ends: shape resolves no property.
func (s *spec) shape(schema ymap) *shape {
	if ref, ok := schema["$ref"].(string); ok {
		_, name, target := s.component(ref)
		if done, ok := s.shapes[name]; ok {
			return done
		}
		sh := s.shape(target)
		// A component composed with allOf keeps its own name, not its part's;
		// one that is an array goes by its items'.
		if _, composed := target["allOf"]; composed || sh.name == "" {
			sh.name = name
		}
		s.shapes[name] = sh
		return sh
	}
	if only := nullableOf(schema); only != nil {
		return s.shape(only)
	}
	sh := &shape{props: map[string]ymap{}, moved: map[string]string{}}
	if items, ok := schema["items"].(ymap); ok {
		return s.shape(items)
	}
	props, _ := schema["properties"].(ymap)
	for k, v := range props {
		sh.props[k], _ = v.(ymap)
	}
	sh.enum = tags(ymap{"tags": schema["enum"]})
	s.omitted(schema, sh)
	sh.values, _ = schema["additionalProperties"].(ymap)
	for _, kind := range []string{"oneOf", "anyOf"} {
		list, _ := schema[kind].([]any)
		for _, v := range list {
			if v, ok := v.(ymap); ok && !isNull(v) {
				sh.variants = append(sh.variants, v)
			}
		}
	}
	all, _ := schema["allOf"].([]any)
	for _, part := range all {
		p, _ := part.(ymap)
		sh.add(s.shape(p))
	}
	return sh
}

// nullableOf is the schema that a union of one schema and null makes
// nullable, or nil when schema is no such union.
func nullableOf(schema ymap) ymap {
	for _, kind := range []string{"oneOf", "anyOf"} {
		list, _ := schema[kind].([]any)
		if len(list) != 2 {
			continue
		}
		a, _ := list[0].(ymap)
		b, _ := list[1].(ymap)
		switch {
		case isNull(b):
			return a
		case isNull(a):
			return b
		}
	}
	return nil
}

func isNull(schema ymap) bool { return schema["type"] == "null" }

// add merges a member of an allOf into sh, which takes its name from the
// first named one: an inline allOf wraps one reference to describe it.
func (sh *shape) add(part *shape) {
	if sh.name == "" {
		sh.name = part.name
	}
	for k, v := range part.props {
		if _, ok := sh.props[k]; !ok {
			sh.props[k] = v
		}
	}
	if len(sh.enum) == 0 {
		sh.enum = part.enum
	}
	maps.Copy(sh.moved, part.moved)
	sh.variants = append(sh.variants, part.variants...)
	if sh.values == nil {
		sh.values = part.values
	}
}

// omitted reads where the fields a schema leaves out are answered and, for a
// reference, adds those its projection serves nowhere, from the GraphQL
// schema it projects.
func (s *spec) omitted(schema ymap, sh *shape) {
	left, _ := schema[omittedMembers].(ymap)
	for k, why := range left {
		why, _ := why.(string)
		if m := movedField.FindStringSubmatch(why); m != nil {
			sh.moved[k] = m[1] + m[2]
		}
	}
	owner, _ := schema["x-graphql-type"].(string)
	if s.graph == nil || len(left) == 0 {
		return
	}
	t := s.graph.Type(owner)
	if t == nil {
		return
	}
	for _, f := range t.Fields {
		if why, ok := left[f.Name].(string); ok && !strings.HasPrefix(why, servedElsewhere) {
			sh.props[f.Name] = s.project(f.Type.Named().Name)
		}
	}
}

// project is a reference to the component of the GraphQL type name, added
// when the reference reaches the type only through a field it omits. A type
// with its own route is held by its Ref.
func (s *spec) project(name string) ymap {
	schemas := s.components["schemas"]
	for _, c := range []string{name + "Ref", name} {
		if _, ok := schemas[c]; ok {
			return ymap{"$ref": componentsPrefix + "schemas/" + c}
		}
	}
	t := s.graph.Type(name)
	if t == nil || t.Kind == refgen.KindScalar {
		return ymap{"type": "string"}
	}
	c := ymap{"x-graphql-type": name}
	schemas[name] = c
	props := ymap{}
	for _, f := range t.Fields {
		props[f.Name] = s.project(f.Type.Named().Name)
	}
	c["properties"] = props
	var values, variants []any
	for _, v := range t.EnumValues {
		values = append(values, v.Name)
	}
	for _, m := range t.PossibleTypes {
		variants = append(variants, s.project(m.Name))
	}
	c["enum"], c["oneOf"] = values, variants
	return ymap{"$ref": componentsPrefix + "schemas/" + name}
}

// retired reports whether the GraphQL schema deprecates the member name,
// Type.member, or describes it as disabled.
func (s *spec) retired(name string) bool {
	owner, member, _ := strings.Cut(name, ".")
	if s.graph == nil || s.graph.Type(owner) == nil {
		return false
	}
	t := s.graph.Type(owner)
	for _, f := range t.Fields {
		if f.Name == member {
			return f.IsDeprecated
		}
	}
	for _, v := range t.EnumValues {
		if v.Name == member {
			return v.IsDeprecated || strings.HasPrefix(v.Description, disabledMember)
		}
	}
	return false
}

// merged is sh with every variant's fields, for a union the other document
// does not have.
func (s *spec) merged(sh *shape) map[string]ymap {
	if len(sh.variants) == 0 {
		return sh.props
	}
	out := maps.Clone(sh.props)
	for _, v := range sh.variants {
		for k, p := range s.merged(s.shape(v)) {
			if _, ok := out[k]; !ok {
				out[k] = p
			}
		}
	}
	return out
}

// content is the schema of a request body or a response.
func (s *spec) content(node any) ymap {
	types, _ := s.deref(node)["content"].(ymap)
	for _, t := range sortedKeys(types) {
		media, _ := types[t].(ymap)
		if schema, ok := media["schema"].(ymap); ok {
			return schema
		}
	}
	return nil
}

// answer is the schema of an operation's 2xx answer.
func (s *spec) answer(op ymap) ymap {
	responses, _ := op["responses"].(ymap)
	for _, code := range sortedKeys(responses) {
		if strings.HasPrefix(code, "2") {
			if schema := s.content(responses[code]); schema != nil {
				return schema
			}
		}
	}
	return nil
}

// shapes compares the members of matched operations' bodies and collects
// the gaps, each once with every operation it occurs in.
type shapes struct {
	reference, served *spec
	reg               *ParityRegisters
	// handled holds the served operations product code answers, by
	// operationId and by route.
	handled map[string]bool
	gaps    map[string]*Gap
}

func (c *shapes) add(g Gap) {
	found := c.gaps[g.key()]
	if found == nil {
		c.gaps[g.key()] = &g
		return
	}
	for _, op := range g.Operations {
		if !slices.Contains(found.Operations, op) {
			found.Operations = append(found.Operations, op)
		}
	}
}

// operation compares one reference operation with its served match.
func (c *shapes) operation(id string, r, s ymap) {
	w := walk{shapes: c, op: id, seen: map[string]bool{}}
	if body := c.reference.content(r["requestBody"]); body != nil {
		w.kind = GapRequestField
		w.compare(body, c.served.content(s["requestBody"]), id)
	}
	if body := c.reference.answer(r); body != nil {
		w.kind = GapResponseField
		answer := c.served.answer(s)
		// A served list is a page of the reference's array.
		//
		// ref: decision 0003
		if items, ok := c.served.shape(answer).props["items"]; ok {
			if _, own := c.reference.shape(body).props["items"]; !own {
				answer = items
			}
		}
		w.compare(body, answer, id)
	}
}

// walk compares the schemas one operation reaches in one direction.
type walk struct {
	*shapes
	op   string
	kind GapKind
	seen map[string]bool
}

func (w *walk) gap(kind GapKind, name string) {
	if _, ok := w.reg.SupersededMembers[name]; !ok {
		w.add(Gap{Kind: kind, Name: name, Retired: w.reference.retired(name), Operations: []string{w.op}})
	}
}

// compare records what the served schema lacks of the reference's. at names
// an inline schema by where it is.
func (w *walk) compare(reference, served ymap, at string) {
	r, s := w.reference.shape(reference), w.served.shape(served)
	if r.name != "" {
		at = r.name
	}
	key := string(w.kind) + " " + at + " " + s.name
	if w.seen[key] {
		return
	}
	w.seen[key] = true
	// A served schema without an enum refuses no value.
	if len(s.enum) > 0 {
		for _, v := range r.enum {
			if !slices.Contains(s.enum, v) && !slices.Contains(s.enum, w.reg.renameMember(at, v)) {
				w.gap(GapEnumValue, at+"."+v)
			}
		}
	}
	if r.values != nil && s.values != nil {
		w.compare(r.values, s.values, at+".*")
	}
	have := w.served.merged(s)
	for _, v := range r.variants {
		w.variant(v, s, have, at)
	}
	w.fields(r.props, have, s.moved, at)
}

// variant compares one member of a reference union with the served union's
// member of the same name.
func (w *walk) variant(v ymap, s *shape, have map[string]ymap, at string) {
	want := w.reference.shape(v)
	for _, candidate := range s.variants {
		if name := w.served.shape(candidate).name; name != "" &&
			(name == want.name || name == w.reg.renameID(want.name)) {
			w.compare(v, candidate, at)
			return
		}
	}
	if len(s.variants) > 0 && want.name != "" {
		w.gap(GapEnumValue, at+"."+want.name)
		return
	}
	w.fields(w.reference.merged(want), have, s.moved, at)
}

func (w *walk) fields(want, have map[string]ymap, moved map[string]string, at string) {
	for _, k := range sortedKeys(want) {
		p, ok := have[k]
		if !ok {
			p, ok = have[w.reg.renameMember(at, k)]
		}
		if !ok {
			if _, beside := have[moved[k]]; !beside && !w.handled[moved[k]] {
				w.gap(w.kind, at+"."+k)
			}
			continue
		}
		w.compare(want[k], p, at+"."+k)
	}
}

// retiredField reports whether the reference deprecates the field that name,
// Type.field in the served document's names, is served for.
func (c *shapes) retiredField(name string) bool {
	owner, field, _ := strings.Cut(name, ".")
	return c.reference.retired(name) || c.reference.retired(c.reg.referenceID(owner)+"."+field)
}

// sorted lists the gaps by kind and name.
func (c *shapes) sorted() []Gap {
	out := make([]Gap, 0, len(c.gaps))
	for _, k := range sortedKeys(c.gaps) {
		g := *c.gaps[k]
		slices.Sort(g.Operations)
		out = append(out, g)
	}
	return out
}

// Text describes the gap for a reader who must act on it.
func (g Gap) Text() string {
	where := ""
	if len(g.Operations) > 0 {
		where = " (" + g.Operations[0]
		if n := len(g.Operations) - 1; n > 0 {
			where += fmt.Sprintf(" and %d more", n)
		}
		where += ")"
	}
	switch {
	case g.Kind != GapUnsetField:
		return fmt.Sprintf("%s %s%s is not served", g.Kind, g.Name, where)
	case g.Value == "":
		return fmt.Sprintf("response field %s%s is set by no code", g.Name, where)
	}
	return fmt.Sprintf("response field %s%s is only ever %s", g.Name, where, g.Value)
}
