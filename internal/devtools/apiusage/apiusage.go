package apiusage

import (
	"errors"
	"fmt"
	"go/ast"
	"go/token"
	"go/types"
	"io/fs"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

const (
	serverType = "apiServer"
	stubType   = "UnimplementedStrict"
)

// ErrLayout is returned when the source lacks a type Read starts from.
var ErrLayout = errors.New("apiusage: not found in the source")

// Usage is what Read finds.
type Usage struct {
	// Handled maps every operationId of the API to whether product code
	// answers it.
	Handled map[string]bool
	// Unset lists the response fields no product code gives a value, by
	// type and name.
	Unset []Unset
}

// Unset is one response field product code gives no value of its own.
type Unset struct {
	Type  string // the generated type, named as its schema is
	Field string // the JSON name
	// Value is the only literal ever assigned, or "" when nothing is.
	Value string
	// Operations are the operationIds whose answers can hold the field.
	Operations []string
}

// Name is the field as a register names it, Type.field.
func (u Unset) Name() string { return u.Type + "." + u.Field }

// Read type-checks the product under fsys, the repository's root, and finds
// its unhandled operations and unset response fields.
func Read(fsys fs.FS) (*Usage, error) {
	l := newLoader(fsys)
	app, err := l.Import(appPackage)
	if err == nil {
		err = l.err
	}
	if err != nil {
		return nil, err
	}
	api := l.types[apiPackage]
	if api == nil {
		return nil, fmt.Errorf("%w: %s", ErrLayout, apiPackage)
	}
	server := app.Scope().Lookup(serverType)
	if server == nil {
		return nil, fmt.Errorf("%w: %s.%s", ErrLayout, appPackage, serverType)
	}
	methods := stubs(l.sources[apiPackage].files)
	if len(methods) == 0 {
		return nil, fmt.Errorf("%w: %s.%s", ErrLayout, apiPackage, stubType)
	}
	u := &Usage{Handled: map[string]bool{}}
	for method, id := range methods {
		obj, _, _ := types.LookupFieldOrMethod(server.Type(), true, api, method)
		fn, ok := obj.(*types.Func)
		u.Handled[id] = ok && receiver(fn) != stubType
	}
	w := newWrites(api)
	for p, src := range l.sources {
		if src.info != nil && !strings.Contains(p, "/gen/") {
			w.scan(src)
		}
	}
	u.Unset = w.unset(l.sources[apiPackage].files, api, methods, u.Handled)
	return u, nil
}

// stubs maps each method of the stub server to its operationId, which its
// body names.
func stubs(files []*ast.File) map[string]string {
	out := map[string]string{}
	for _, f := range files {
		for _, d := range f.Decls {
			fn, ok := d.(*ast.FuncDecl)
			if !ok || fn.Recv == nil || len(fn.Recv.List) == 0 {
				continue
			}
			if id, ok := fn.Recv.List[0].Type.(*ast.Ident); !ok || id.Name != stubType {
				continue
			}
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				kv, ok := n.(*ast.KeyValueExpr)
				if !ok {
					return true
				}
				key, _ := kv.Key.(*ast.Ident)
				val, _ := kv.Value.(*ast.BasicLit)
				if key != nil && key.Name == "OperationID" && val != nil {
					out[fn.Name.Name], _ = strconv.Unquote(val.Value)
				}
				return true
			})
		}
	}
	return out
}

func receiver(fn *types.Func) string {
	recv := fn.Signature().Recv()
	if recv == nil {
		return ""
	}
	if n, ok := types.Unalias(deref(recv.Type())).(*types.Named); ok {
		return n.Obj().Name()
	}
	return ""
}

func deref(t types.Type) types.Type {
	if p, ok := types.Unalias(t).(*types.Pointer); ok {
		return p.Elem()
	}
	return t
}

// structOf is the struct t or the type it points to is, if it is one.
func structOf(t types.Type) (*types.Struct, bool) {
	if t == nil {
		return nil, false
	}
	s, ok := deref(t).Underlying().(*types.Struct)
	return s, ok
}

// writes collects the assignments to the fields of the generated structs.
// A type declared as another keeps its fields' identities, so an assignment
// through either counts for both.
type writes struct {
	api    *types.Package
	values map[*types.Var]map[string]bool // each value assigned; "" is computed
	built  map[*types.Var]bool            // a field whose struct some code builds
	left   map[*types.Var]bool            // a field some composite literal leaves out
	named  map[string]bool                // names assigned on an expression with no type
}

func newWrites(api *types.Package) *writes {
	return &writes{
		api: api, values: map[*types.Var]map[string]bool{},
		built: map[*types.Var]bool{}, left: map[*types.Var]bool{}, named: map[string]bool{},
	}
}

func (w *writes) set(o types.Object, value string) {
	v, ok := o.(*types.Var)
	if !ok || !v.IsField() || v.Pkg() != w.api {
		return
	}
	if w.values[v] == nil {
		w.values[v] = map[string]bool{}
	}
	w.values[v][value] = true
}

// build records that t's struct is built, and with all that every field of
// it is given a computed value.
func (w *writes) build(t types.Type, all bool) {
	s, ok := structOf(t)
	if !ok {
		return
	}
	for f := range s.Fields() {
		if f.Pkg() != w.api {
			return
		}
		w.built[f] = true
		if all {
			w.set(f, "")
		}
	}
}

func (w *writes) scan(src *source) {
	for _, f := range src.files {
		// An empty literal a function returns beside an error is no answer.
		discarded := map[ast.Expr]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.ReturnStmt:
				if len(x.Results) > 1 {
					discarded[x.Results[0]] = true
				}
			case *ast.CompositeLit:
				w.literal(src.info, x, len(x.Elts) == 0 && discarded[x])
			case *ast.ValueSpec:
				if x.Type != nil {
					w.build(src.info.Types[x.Type].Type, false)
				}
			case *ast.AssignStmt:
				for i, l := range x.Lhs {
					value := ""
					if len(x.Lhs) == len(x.Rhs) && x.Tok == token.ASSIGN {
						value = literal(src.info, x.Rhs[i])
					}
					// A statement that sets anything but the zero value
					// leaves the zero value where it does not run, so
					// the field has two.
					if !zero[value] {
						value = ""
					}
					w.assign(src.info, l, value)
				}
			case *ast.IncDecStmt:
				w.assign(src.info, x.X, "")
			case *ast.RangeStmt:
				w.assign(src.info, x.Key, "")
				w.assign(src.info, x.Value, "")
			case *ast.UnaryExpr:
				if x.Op == token.AND {
					w.assign(src.info, x.X, "")
				}
			case *ast.CallExpr:
				w.call(src.info, x)
			}
			return true
		})
	}
}

func (w *writes) literal(info *types.Info, x *ast.CompositeLit, discarded bool) {
	keyed := true
	given := map[types.Object]bool{}
	for _, e := range x.Elts {
		kv, ok := e.(*ast.KeyValueExpr)
		if !ok {
			keyed = false
			continue
		}
		if id, ok := kv.Key.(*ast.Ident); ok {
			given[info.Uses[id]] = true
			w.set(info.Uses[id], literal(info, kv.Value))
		}
	}
	t := info.Types[x].Type
	w.build(t, !keyed)
	if s, ok := structOf(t); ok && keyed && !discarded && w.generated(t) {
		for f := range s.Fields() {
			if !given[f] {
				w.left[f] = true
			}
		}
	}
}

// assign records an assignment to the field l selects, or to an element or
// a member of it.
func (w *writes) assign(info *types.Info, l ast.Expr, value string) {
	switch x := l.(type) {
	case *ast.IndexExpr:
		w.assign(info, x.X, "")
	case *ast.StarExpr:
		w.assign(info, x.X, value)
	case *ast.ParenExpr:
		w.assign(info, x.X, value)
	case *ast.SelectorExpr:
		if o := info.Uses[x.Sel]; o != nil {
			w.set(o, value)
			w.build(info.Types[x.X].Type, false)
			return
		}
		w.named[x.Sel.Name] = true
	}
}

// call records what a conversion or a method call sets: converting a value
// to a generated type sets every field, and a pointer method called on a
// field, such as a union's FromX, sets that field, as decoding into the
// value a field points to does.
func (w *writes) call(info *types.Info, x *ast.CallExpr) {
	if tv, ok := info.Types[x.Fun]; ok && tv.IsType() {
		if len(x.Args) == 1 && !w.generated(info.Types[x.Args[0]].Type) {
			w.build(tv.Type, true)
		}
		return
	}
	sel, ok := x.Fun.(*ast.SelectorExpr)
	if !ok {
		return
	}
	if sel.Sel.Name == "Unmarshal" && len(x.Args) == 2 {
		w.assign(info, x.Args[1], "")
	}
	if fn, ok := info.Uses[sel.Sel].(*types.Func); ok {
		if recv := fn.Signature().Recv(); recv != nil {
			if _, ok := types.Unalias(recv.Type()).(*types.Pointer); ok {
				w.assign(info, sel.X, "")
			}
		}
	}
}

// generated reports whether t's fields are a generated struct's.
func (w *writes) generated(t types.Type) bool {
	s, ok := structOf(t)
	return ok && s.NumFields() > 0 && s.Field(0).Pkg() == w.api
}

// zero holds the literals that leave a field as a struct starts out.
var zero = map[string]bool{"nil": true, "false": true, "0": true, `""`: true, "{}": true, "[]": true}

// literal is x as written when it is the same value on every call: nil, a
// constant, an empty composite, or a pointer helper's call that wraps one
// of them. It is "" for anything else.
func literal(info *types.Info, x ast.Expr) string {
	tv := info.Types[x]
	switch e := x.(type) {
	case *ast.ParenExpr:
		return literal(info, e.X)
	case *ast.UnaryExpr:
		if _, ok := e.X.(*ast.CompositeLit); ok && e.Op == token.AND {
			return literal(info, e.X)
		}
	case *ast.CompositeLit:
		if len(e.Elts) == 0 {
			if tv.Type != nil {
				if _, ok := tv.Type.Underlying().(*types.Struct); ok {
					return "{}"
				}
			}
			return "[]"
		}
	case *ast.CallExpr:
		if len(e.Args) == 1 && tv.Value == nil && (info.Types[e.Fun].IsType() || points(tv.Type, info.Types[e.Args[0]].Type)) {
			return literal(info, e.Args[0])
		}
	}
	switch {
	case tv.IsNil():
		return "nil"
	case tv.Value != nil:
		return tv.Value.ExactString()
	}
	return ""
}

// points reports whether t is a pointer to a value of type arg, as a pointer
// helper returns. A function from a type to itself computes its result.
func points(t, arg types.Type) bool {
	if t == nil || arg == nil {
		return false
	}
	p, ok := t.Underlying().(*types.Pointer)
	return ok && types.Identical(p.Elem().Underlying(), types.Default(arg).Underlying())
}

// answer matches the generated types of an operation's 2xx answers, which
// open with its method's name.
var answer = regexp.MustCompile(`^(\w+?)2\d\d\w*Response$`)

func (w *writes) unset(files []*ast.File, api *types.Package, methods map[string]string, handled map[string]bool) []Unset {
	names := declared(files)
	found := map[*types.Var]*Unset{}
	scope := api.Scope()
	for _, name := range scope.Names() {
		m := answer.FindStringSubmatch(name)
		if m == nil {
			continue
		}
		op, ok := methods[m[1]]
		if !ok || !handled[op] {
			continue
		}
		w.reach(scope.Lookup(name).Type(), map[types.Type]bool{}, func(f *types.Var, tag string) {
			value, unset := w.value(f)
			if !unset {
				return
			}
			if found[f] == nil {
				found[f] = &Unset{Type: names.of(f), Field: tag, Value: value}
			}
			if u := found[f]; !slices.Contains(u.Operations, op) {
				u.Operations = append(u.Operations, op)
			}
		})
	}
	out := make([]Unset, 0, len(found))
	for _, u := range found {
		slices.Sort(u.Operations)
		out = append(out, *u)
	}
	slices.SortFunc(out, func(a, b Unset) int { return strings.Compare(a.Name(), b.Name()) })
	return out
}

// value reports whether f is unset, and its only literal value if it has
// one. A literal that some other keyed construction of the struct leaves out has
// the zero value beside it, and an enum with a single value can hold no
// other, so neither is unset.
func (w *writes) value(f *types.Var) (string, bool) {
	if !w.built[f] || w.named[f.Name()] {
		return "", false
	}
	values := slices.Collect(maps.Keys(w.values[f]))
	switch {
	case len(values) == 0:
		return "", true
	case len(values) > 1, values[0] == "":
		return "", false
	case !zero[values[0]] && (w.left[f] || w.single(f.Type())):
		return "", false
	}
	return values[0], true
}

// single reports whether t is an enum with one value.
func (w *writes) single(t types.Type) bool {
	n, ok := types.Unalias(deref(t)).(*types.Named)
	if !ok {
		return false
	}
	count := 0
	scope := w.api.Scope()
	for _, name := range scope.Names() {
		if c, ok := scope.Lookup(name).(*types.Const); ok && types.Identical(c.Type(), n) {
			count++
		}
	}
	return count == 1
}

// reach calls visit for every JSON field a value of t can hold, through
// slices, maps, pointers and the members of a union.
func (w *writes) reach(t types.Type, seen map[types.Type]bool, visit func(*types.Var, string)) {
	t = types.Unalias(t)
	if seen[t] {
		return
	}
	seen[t] = true
	switch x := t.(type) {
	case *types.Pointer:
		w.reach(x.Elem(), seen, visit)
	case *types.Slice:
		w.reach(x.Elem(), seen, visit)
	case *types.Map:
		w.reach(x.Elem(), seen, visit)
	case *types.Named:
		if x.Obj().Pkg() != w.api {
			return
		}
		for m := range x.Methods() {
			if strings.HasPrefix(m.Name(), "From") && m.Signature().Params().Len() == 1 {
				w.reach(m.Signature().Params().At(0).Type(), seen, visit)
			}
		}
		w.reach(x.Underlying(), seen, visit)
	case *types.Struct:
		for i := range x.NumFields() {
			f := x.Field(i)
			tag, _, _ := strings.Cut(reflect.StructTag(x.Tag(i)).Get("json"), ",")
			if tag != "" && tag != "-" {
				visit(f, tag)
			}
			if f.Exported() {
				w.reach(f.Type(), seen, visit)
			}
		}
	}
}

// declarations finds the type a field is declared in by position.
type declarations []*ast.TypeSpec

func declared(files []*ast.File) declarations {
	var out declarations
	for _, f := range files {
		for _, d := range f.Decls {
			if g, ok := d.(*ast.GenDecl); ok && g.Tok == token.TYPE {
				for _, s := range g.Specs {
					out = append(out, s.(*ast.TypeSpec))
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b *ast.TypeSpec) int { return int(a.Pos() - b.Pos()) })
	return out
}

func (d declarations) of(f *types.Var) string {
	i, _ := slices.BinarySearchFunc(d, f.Pos(), func(s *ast.TypeSpec, p token.Pos) int { return int(s.End() - p) })
	return d[i].Name.Name
}
