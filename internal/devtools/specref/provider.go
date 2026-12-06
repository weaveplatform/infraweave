package specref

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"reflect"
	"sort"
	"strconv"
	"strings"

	refgen "github.com/weaveplatform/infraweave/test/specref"
)

// providerPrefix is the Terraform type prefix of every Spacelift resource.
const providerPrefix = "spacelift_"

// ReadProviderTarball scans the provider source for GraphQL operations.
// Every graphql tag is collected; the caller keeps those naming a root field,
// which drops nested selections such as `graphql:"localPreviewEnabled"`.
func ReadProviderTarball(tgz []byte) (*refgen.TerraformOperations, error) {
	ops := &refgen.TerraformOperations{
		Resources:   map[string][]string{},
		DataSources: map[string][]string{},
	}
	err := walkTarball(tgz, func(p string, content []byte) error {
		dir, file := path.Split(p)
		if dir != "spacelift/" || strings.HasSuffix(file, "_test.go") ||
			!strings.HasSuffix(file, ".go") {
			return nil
		}
		var target map[string][]string
		var name string
		switch {
		case strings.HasPrefix(file, "resource_"):
			target, name = ops.Resources, strings.TrimPrefix(file, "resource_")
		case strings.HasPrefix(file, "data_"):
			target, name = ops.DataSources, strings.TrimPrefix(file, "data_")
		default:
			return nil
		}
		fields, err := graphqlTagFields(p, content)
		if err != nil {
			return err
		}
		if len(fields) > 0 {
			target[providerPrefix+strings.TrimSuffix(name, ".go")] = fields
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ops, nil
}

// graphqlTagFields returns the sorted, de-duplicated field names named by
// graphql struct tags in a Go source file.
func graphqlTagFields(filename string, src []byte) ([]string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), filename, src, parser.SkipObjectResolution)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", filename, err)
	}
	seen := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		field, ok := n.(*ast.Field)
		if !ok || field.Tag == nil {
			return true
		}
		raw, err := strconv.Unquote(field.Tag.Value)
		if err != nil {
			return true
		}
		tag := reflect.StructTag(raw).Get("graphql")
		name, _, _ := strings.Cut(tag, "(")
		if name = strings.TrimSpace(name); name != "" && !strings.HasPrefix(name, "...") {
			seen[name] = true
		}
		return true
	})
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	return out, nil
}
