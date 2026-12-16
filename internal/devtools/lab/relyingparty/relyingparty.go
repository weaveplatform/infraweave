package relyingparty

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/hclsyntax"
)

// ErrRoot is returned for a root that cannot be read or parsed, and for one
// whose evaluation fails.
var ErrRoot = errors.New("relying-party root")

// errUnfit names a value of a shape the evaluation cannot use.
var errUnfit = errors.New("unusable value")

// Root is a relying-party root as its files declare it.
type Root struct {
	variables []*hclsyntax.Block
	locals    []*hclsyntax.Attribute
	blocks    []block
	outputs   []*hclsyntax.Block
	// expressions are every attribute's expression, which the references
	// to computed attributes are collected from.
	expressions []hclsyntax.Expression
}

// block is one resource or data block.
type block struct {
	data       bool
	typ, name  string
	body       *hclsyntax.Body
	forEach    hclsyntax.Expression
	hasForEach bool
}

// address is the block's reference: <type>.<name>, or data.<type>.<name>.
func (b block) address() string {
	if b.data {
		return "data." + b.typ + "." + b.name
	}
	return b.typ + "." + b.name
}

// Load reads the root at dir.
func Load(dir string) (Root, error) {
	return LoadFS(os.DirFS(dir))
}

// LoadFS reads the root whose .tf files are at the top of fsys.
func LoadFS(fsys fs.FS) (Root, error) {
	names, err := fs.Glob(fsys, "*.tf")
	if err != nil {
		return Root{}, fmt.Errorf("%w: %w", ErrRoot, err)
	}
	if len(names) == 0 {
		return Root{}, fmt.Errorf("%w: no .tf file", ErrRoot)
	}
	var r Root
	for _, name := range names {
		raw, err := fs.ReadFile(fsys, name)
		if err != nil {
			return Root{}, fmt.Errorf("%w: %w", ErrRoot, err)
		}
		file, diags := hclsyntax.ParseConfig(raw, name, hcl.InitialPos)
		if diags.HasErrors() {
			return Root{}, fmt.Errorf("%w: %w", ErrRoot, diags)
		}
		r.add(file.Body.(*hclsyntax.Body)) //nolint:forcetypeassert // hclsyntax always parses to its own body
	}
	return r, nil
}

func (r *Root) add(body *hclsyntax.Body) {
	_ = hclsyntax.VisitAll(body, func(n hclsyntax.Node) hcl.Diagnostics {
		if a, ok := n.(*hclsyntax.Attribute); ok {
			r.expressions = append(r.expressions, a.Expr)
		}
		return nil
	})
	for _, b := range body.Blocks {
		switch {
		case b.Type == "variable" && len(b.Labels) == 1:
			r.variables = append(r.variables, b)
		case b.Type == "locals":
			for _, name := range sortedKeys(b.Body.Attributes) {
				r.locals = append(r.locals, b.Body.Attributes[name])
			}
		case b.Type == "output" && len(b.Labels) == 1:
			r.outputs = append(r.outputs, b)
		case (b.Type == "resource" || b.Type == "data") && len(b.Labels) == 2:
			rb := block{data: b.Type == "data", typ: b.Labels[0], name: b.Labels[1], body: b.Body}
			if a, ok := b.Body.Attributes["for_each"]; ok {
				rb.forEach, rb.hasForEach = a.Expr, true
			}
			r.blocks = append(r.blocks, rb)
		}
	}
}

// Resources are the names of the root's blocks by type, sorted; a data
// source's type is data.<type>.
func (r Root) Resources() map[string][]string {
	out := map[string][]string{}
	for _, b := range r.blocks {
		typ := b.typ
		if b.data {
			typ = "data." + typ
		}
		out[typ] = append(out[typ], b.name)
	}
	for _, names := range out {
		slices.Sort(names)
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
