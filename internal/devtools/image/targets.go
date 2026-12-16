package image

import (
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
)

// Target is one image the bake file declares.
type Target struct {
	// Name is the bake target, such as server or runner-pulumi.
	Name string
	// Dockerfile is the target's Dockerfile, relative to the repository
	// root.
	Dockerfile string
	// Context is the target's build context as the bake file's variable
	// defaults resolve it.
	Context string
}

// cwdPrefix marks a bake dockerfile relative to the directory bake runs
// in, the repository root, rather than to the target's context.
const cwdPrefix = "cwd://"

// Targets lists the targets the bake file under root declares, in file
// order, without running Docker: a plan of what a change selects needs no
// daemon. Each top-level target block whose label does not start with _
// is one target named by its label, or, with a matrix, one per value of
// its one list of string literals, named by its name attribute evaluated
// with that value. Its dockerfile and context are evaluated with the
// matrix value and the defaults of the file's variable blocks; one the
// block does not set comes from the first block of its inherits that sets
// it, a context set nowhere is bake's default, the root, and a dockerfile
// set nowhere is the context's Dockerfile. A block it cannot evaluate,
// such as a matrix of two keys, a matrix value that is not a string
// literal or a function call, fails naming the block and the attribute:
// a shorter list would hide an image from what selects it.
func Targets(root string) ([]Target, error) {
	src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(BakeFile))) //nolint:gosec // the repository's bake file
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrImage, err)
	}
	file, diags := hclsyntax.ParseConfig(src, BakeFile, hcl.InitialPos)
	if diags.HasErrors() {
		return nil, fmt.Errorf("%w: %w", ErrImage, diags)
	}
	body := file.Body.(*hclsyntax.Body) //nolint:forcetypeassert // hclsyntax always parses to its own body
	variables := map[string]cty.Value{}
	blocks := map[string]*hclsyntax.Block{}
	var order []*hclsyntax.Block
	for _, b := range body.Blocks {
		if len(b.Labels) != 1 {
			continue
		}
		switch b.Type {
		case "variable":
			value := cty.StringVal("")
			if attr, ok := b.Body.Attributes["default"]; ok {
				if value, err = literal(attr.Expr, b, "default", nil); err != nil {
					return nil, err
				}
			}
			variables[b.Labels[0]] = value
		case "target":
			blocks[b.Labels[0]] = b
			order = append(order, b)
		}
	}
	var out []Target
	for _, b := range order {
		if strings.HasPrefix(b.Labels[0], "_") {
			continue
		}
		listed, err := targetsOf(b, blocks, variables)
		if err != nil {
			return nil, err
		}
		out = append(out, listed...)
	}
	return out, nil
}

// targetsOf is the target block b, or the targets its matrix generates.
func targetsOf(b *hclsyntax.Block, blocks map[string]*hclsyntax.Block, variables map[string]cty.Value) ([]Target, error) {
	attr, ok := b.Body.Attributes["matrix"]
	if !ok {
		t, err := resolve(b, b.Labels[0], blocks, variables)
		return []Target{t}, err
	}
	key, values, err := matrix(b, attr)
	if err != nil {
		return nil, err
	}
	name, ok := b.Body.Attributes["name"]
	if !ok {
		return nil, fmt.Errorf("%w: %s: target %q has a matrix and no name", ErrImage, BakeFile, b.Labels[0])
	}
	out := make([]Target, 0, len(values))
	for _, v := range values {
		vars := maps.Clone(variables)
		vars[key] = cty.StringVal(v)
		n, err := literal(name.Expr, b, "name", vars)
		if err != nil {
			return nil, err
		}
		t, err := resolve(b, n.AsString(), blocks, vars)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// matrix is the one key of a matrix attribute and its string values.
func matrix(b *hclsyntax.Block, attr *hclsyntax.Attribute) (string, []string, error) {
	fail := func(why string) (string, []string, error) {
		return "", nil, fmt.Errorf("%w: %s: target %q: matrix: %s", ErrImage, BakeFile, b.Labels[0], why)
	}
	v, diags := attr.Expr.Value(nil)
	if diags.HasErrors() {
		return fail(diags.Error())
	}
	if !v.Type().IsObjectType() || v.LengthInt() != 1 {
		return fail("not an object of one key")
	}
	var key string
	var list cty.Value
	for k, l := range v.AsValueMap() {
		key, list = k, l
	}
	if !list.Type().IsTupleType() && !list.Type().IsListType() {
		return fail(key + " is not a list")
	}
	var values []string
	for _, item := range list.AsValueSlice() {
		if item.Type() != cty.String || item.IsNull() {
			return fail(key + " holds a value that is not a string literal")
		}
		values = append(values, item.AsString())
	}
	return key, values, nil
}

// resolve is the target name of block b, its dockerfile and context
// evaluated with vars and taken from its inherits when it sets neither.
func resolve(b *hclsyntax.Block, name string, blocks map[string]*hclsyntax.Block, vars map[string]cty.Value) (Target, error) {
	context, err := inherited(b, "context", blocks, vars, map[string]bool{})
	if err != nil {
		return Target{}, err
	}
	if context == "" {
		context = "."
	}
	dockerfile, err := inherited(b, "dockerfile", blocks, vars, map[string]bool{})
	if err != nil {
		return Target{}, err
	}
	switch {
	case dockerfile == "":
		dockerfile = path.Join(context, "Dockerfile")
	case strings.HasPrefix(dockerfile, cwdPrefix):
		dockerfile = strings.TrimPrefix(dockerfile, cwdPrefix)
	default:
		dockerfile = path.Join(context, dockerfile)
	}
	return Target{Name: name, Dockerfile: path.Clean(dockerfile), Context: context}, nil
}

// inherited is the string attribute name of b, or of the first block of
// its inherits that sets it, or "" when none does. seen holds the blocks
// on the way to b, so a cycle of inherits, which bake refuses too, fails
// while two parents that share an ancestor do not.
func inherited(b *hclsyntax.Block, name string, blocks map[string]*hclsyntax.Block, vars map[string]cty.Value, seen map[string]bool) (string, error) {
	label := b.Labels[0]
	if seen[label] {
		return "", fmt.Errorf("%w: %s: target %q: inherits: a cycle", ErrImage, BakeFile, label)
	}
	seen[label] = true
	defer delete(seen, label)
	if attr, ok := b.Body.Attributes[name]; ok {
		v, err := literal(attr.Expr, b, name, vars)
		if err != nil {
			return "", err
		}
		return v.AsString(), nil
	}
	attr, ok := b.Body.Attributes["inherits"]
	if !ok {
		return "", nil
	}
	v, diags := attr.Expr.Value(&hcl.EvalContext{Variables: vars})
	if diags.HasErrors() || (!v.Type().IsTupleType() && !v.Type().IsListType()) {
		return "", fmt.Errorf("%w: %s: target %q: inherits: not a list of target names", ErrImage, BakeFile, label)
	}
	for _, parent := range v.AsValueSlice() {
		if parent.Type() != cty.String || parent.IsNull() {
			return "", fmt.Errorf("%w: %s: target %q: inherits: not a list of target names", ErrImage, BakeFile, label)
		}
		p, ok := blocks[parent.AsString()]
		if !ok {
			return "", fmt.Errorf("%w: %s: target %q: inherits: no target %q", ErrImage, BakeFile, label, parent.AsString())
		}
		value, err := inherited(p, name, blocks, vars, seen)
		if err != nil || value != "" {
			return value, err
		}
	}
	return "", nil
}

// literal evaluates the attribute name of block b to a string with vars,
// and no functions, which a bake file's targets do not call.
func literal(expr hclsyntax.Expression, b *hclsyntax.Block, name string, vars map[string]cty.Value) (cty.Value, error) {
	v, diags := expr.Value(&hcl.EvalContext{Variables: vars})
	if diags.HasErrors() {
		return cty.NilVal, fmt.Errorf("%w: %s: %s %q: %s: %w", ErrImage, BakeFile, b.Type, b.Labels[0], name, diags)
	}
	if v.Type() != cty.String || v.IsNull() || !v.IsKnown() {
		return cty.NilVal, fmt.Errorf("%w: %s: %s %q: %s: not a string", ErrImage, BakeFile, b.Type, b.Labels[0], name)
	}
	return v, nil
}
