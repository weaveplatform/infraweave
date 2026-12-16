package relyingparty

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/ext/tryfunc"
	"github.com/hashicorp/hcl/v2/ext/typeexpr"
	"github.com/hashicorp/hcl/v2/hclsyntax"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/convert"
	"github.com/zclconf/go-cty/cty/function"
	"github.com/zclconf/go-cty/cty/function/stdlib"
)

// RelyingParty is one entry of the relying_parties output, as the
// deployment manifest carries it. An attribute the root sets to null is
// empty.
type RelyingParty struct {
	Cloud                 string
	CredentialIssuingPath string
	WorkerPoolCloud       string
	Name                  string
	Expect                string
	Grant                 string
	Stack                 string
	Principal             Principal
	Value                 Value
}

// Principal is what a run assumes to reach a relying party. Each cloud's
// roots set the attributes of its own shape: on aws role_arn, region and
// external_id; on azure client_id and tenant_id for an identity a token
// is exchanged for, or tenant_id, subscription_id and scope for the scope
// a principal the run creates is granted; on gcp
// workload_identity_provider, with service_account when the run
// impersonates one and audience when a launcher asks for its token, or
// project and bucket for the bucket a principal the run creates is
// granted. Attributes names those the principal sets, sorted.
type Principal struct {
	RoleARN, Region, ExternalID        string
	ClientID, TenantID, SubscriptionID string
	Scope                              string
	WorkloadIdentityProvider           string
	ServiceAccount, Audience           string
	Project, Bucket                    string
	Attributes                         []string
}

// principalAttributes are the attributes a principal may set, each with
// the field it fills.
var principalAttributes = map[string]func(*Principal) *string{
	"role_arn":                   func(p *Principal) *string { return &p.RoleARN },
	"region":                     func(p *Principal) *string { return &p.Region },
	"external_id":                func(p *Principal) *string { return &p.ExternalID },
	"client_id":                  func(p *Principal) *string { return &p.ClientID },
	"tenant_id":                  func(p *Principal) *string { return &p.TenantID },
	"subscription_id":            func(p *Principal) *string { return &p.SubscriptionID },
	"scope":                      func(p *Principal) *string { return &p.Scope },
	"workload_identity_provider": func(p *Principal) *string { return &p.WorkloadIdentityProvider },
	"service_account":            func(p *Principal) *string { return &p.ServiceAccount },
	"audience":                   func(p *Principal) *string { return &p.Audience },
	"project":                    func(p *Principal) *string { return &p.Project },
	"bucket":                     func(p *Principal) *string { return &p.Bucket },
}

// Value is where a relying party's value is read and the SHA-256 a run
// that read it must answer.
type Value struct {
	Locator, SHA256 string
}

// Instance is one instance of a resource or data block: its address, its
// for_each key, empty for a block without one, its top-level attributes
// but the meta-arguments, and the attributes of each nested block, by the
// block's type, in the order the root writes them. A lifecycle block
// configures Terraform and is left out.
type Instance struct {
	Address    string
	Name, Key  string
	Attributes map[string]cty.Value
	Blocks     map[string][]map[string]cty.Value
}

// Evaluation is a root evaluated for one set of inputs.
type Evaluation struct {
	RelyingParties []RelyingParty
	Outputs        map[string]cty.Value
	instances      map[string][]Instance
}

// Instances are the instances of the blocks of type typ, a data source's
// as data.<type>, in the order of the blocks and then of their keys.
func (e Evaluation) Instances(typ string) []Instance {
	return slices.Clone(e.instances[typ])
}

// metaArguments are the attributes of a block that configure Terraform
// rather than the resource.
var metaArguments = []string{"for_each", "count", "depends_on", "provider"}

// standardAttributes are the computed attributes every instance answers
// besides the ones the root refers to by name.
var standardAttributes = []string{"arn", "id", "name"}

// Evaluate evaluates the root with inputs, by variable name, in place of a
// tfvars file. A variable without an input takes its default; one without
// either, an input the root declares no variable for, a value its type
// refuses, a failed validation, and an expression that does not evaluate
// are ErrRoot.
func (r Root) Evaluate(inputs map[string]cty.Value) (Evaluation, error) {
	vars, err := r.variableValues(inputs)
	if err != nil {
		return Evaluation{}, err
	}
	ctx := &hcl.EvalContext{Variables: map[string]cty.Value{"var": cty.ObjectVal(vars)}, Functions: functions()}
	if err := r.validate(ctx); err != nil {
		return Evaluation{}, err
	}
	keys, err := r.resolve(ctx)
	if err != nil {
		return Evaluation{}, err
	}
	e := Evaluation{Outputs: map[string]cty.Value{}, instances: map[string][]Instance{}}
	for _, b := range r.blocks {
		typ := b.typ
		if b.data {
			typ = "data." + typ
		}
		instances, err := r.instances(ctx, b, keys[b.address()])
		if err != nil {
			return Evaluation{}, err
		}
		e.instances[typ] = append(e.instances[typ], instances...)
	}
	for _, o := range r.outputs {
		a, ok := o.Body.Attributes["value"]
		if !ok {
			return Evaluation{}, fmt.Errorf("%w: output %s has no value", ErrRoot, o.Labels[0])
		}
		v, d := a.Expr.Value(ctx)
		if d.HasErrors() {
			return Evaluation{}, fmt.Errorf("%w: output %s: %w", ErrRoot, o.Labels[0], d)
		}
		e.Outputs[o.Labels[0]] = v
	}
	if e.RelyingParties, err = relyingParties(e.Outputs); err != nil {
		return Evaluation{}, err
	}
	return e, nil
}

// variableValues are the variables' values, each converted to its type.
func (r Root) variableValues(inputs map[string]cty.Value) (map[string]cty.Value, error) {
	declared := map[string]bool{}
	vars := map[string]cty.Value{}
	for _, b := range r.variables {
		name := b.Labels[0]
		declared[name] = true
		ty := cty.DynamicPseudoType
		if a, ok := b.Body.Attributes["type"]; ok {
			t, d := typeexpr.TypeConstraint(a.Expr)
			if d.HasErrors() {
				return nil, fmt.Errorf("%w: var.%s: %w", ErrRoot, name, d)
			}
			ty = t
		}
		v, ok := inputs[name]
		if !ok {
			a, hasDefault := b.Body.Attributes["default"]
			if !hasDefault {
				return nil, fmt.Errorf("%w: var.%s is required", ErrRoot, name)
			}
			var d hcl.Diagnostics
			if v, d = a.Expr.Value(nil); d.HasErrors() {
				return nil, fmt.Errorf("%w: var.%s's default: %w", ErrRoot, name, d)
			}
		}
		converted, err := convert.Convert(v, ty)
		if err != nil {
			return nil, fmt.Errorf("%w: var.%s: %w", ErrRoot, name, err)
		}
		vars[name] = converted
	}
	for _, name := range sortedKeys(inputs) {
		if !declared[name] {
			return nil, fmt.Errorf("%w: the input %s names no variable", ErrRoot, name)
		}
	}
	return vars, nil
}

// validate holds every variable to its validation blocks.
func (r Root) validate(ctx *hcl.EvalContext) error {
	for _, b := range r.variables {
		for _, v := range b.Body.Blocks {
			if v.Type != "validation" {
				continue
			}
			a, ok := v.Body.Attributes["condition"]
			if !ok {
				return fmt.Errorf("%w: var.%s has a validation without a condition", ErrRoot, b.Labels[0])
			}
			holds, d := a.Expr.Value(ctx)
			if d.HasErrors() {
				return fmt.Errorf("%w: var.%s's validation: %w", ErrRoot, b.Labels[0], d)
			}
			if holds.IsNull() || !holds.IsKnown() || holds.Type() != cty.Bool || holds.False() {
				return fmt.Errorf("%w: var.%s: %s", ErrRoot, b.Labels[0], message(v.Body))
			}
		}
	}
	return nil
}

// message is a validation's error_message, or its absence.
func message(body *hclsyntax.Body) string {
	if a, ok := body.Attributes["error_message"]; ok {
		if v, d := a.Expr.Value(nil); !d.HasErrors() && v.Type() == cty.String {
			return v.AsString()
		}
	}
	return "the validation fails"
}

// resolve evaluates every local and every for_each into ctx, each once
// what it refers to is known, and answers each for_each block's keys by
// its address.
func (r Root) resolve(ctx *hcl.EvalContext) (map[string][]string, error) {
	attrs := r.referencedAttributes()
	keys := map[string][]string{}
	locals := map[string]cty.Value{}
	known := func() {
		ctx.Variables["local"] = cty.ObjectVal(locals)
		r.symbols(ctx, attrs, keys)
	}
	for progress := true; progress; {
		progress = false
		known()
		for _, a := range r.locals {
			if _, done := locals[a.Name]; done {
				continue
			}
			if v, d := a.Expr.Value(ctx); !d.HasErrors() && v.IsWhollyKnown() {
				locals[a.Name] = v
				progress = true
			}
		}
		for _, b := range r.blocks {
			if _, done := keys[b.address()]; done || !b.hasForEach {
				continue
			}
			if v, d := b.forEach.Value(ctx); !d.HasErrors() && v.IsWhollyKnown() {
				k, err := instanceKeys(v)
				if err != nil {
					return nil, fmt.Errorf("%w: %s's for_each: %w", ErrRoot, b.address(), err)
				}
				keys[b.address()] = k
				progress = true
			}
		}
	}
	known()
	for _, a := range r.locals {
		if _, done := locals[a.Name]; !done {
			_, d := a.Expr.Value(ctx)
			return nil, fmt.Errorf("%w: local.%s does not evaluate: %w", ErrRoot, a.Name, d)
		}
	}
	for _, b := range r.blocks {
		if _, done := keys[b.address()]; b.hasForEach && !done {
			_, d := b.forEach.Value(ctx)
			return nil, fmt.Errorf("%w: %s's for_each does not evaluate: %w", ErrRoot, b.address(), d)
		}
	}
	return keys, nil
}

// instanceKeys are the keys of a for_each value: a map's or an object's
// keys, or a set's strings.
func instanceKeys(v cty.Value) ([]string, error) {
	switch {
	case v.IsNull():
		return nil, fmt.Errorf("%w: it is null", errUnfit)
	case v.Type().IsMapType() || v.Type().IsObjectType():
		return sortedKeys(v.AsValueMap()), nil
	case v.Type().IsSetType() && v.Type().ElementType() == cty.String:
		var out []string
		for _, e := range v.AsValueSlice() {
			out = append(out, e.AsString())
		}
		slices.Sort(out)
		return out, nil
	}
	return nil, fmt.Errorf("%w: it is a %s, not a map or a set of strings", errUnfit, v.Type().FriendlyName())
}

// instances evaluates b's attributes for each of its keys.
func (r Root) instances(ctx *hcl.EvalContext, b block, keys []string) ([]Instance, error) {
	if !b.hasForEach {
		in, err := instance(ctx, b, b.address(), "")
		return []Instance{in}, err
	}
	values, _ := b.forEach.Value(ctx)
	var out []Instance
	for _, k := range keys {
		value := cty.StringVal(k)
		if values.Type().IsMapType() || values.Type().IsObjectType() {
			value = values.AsValueMap()[k]
		}
		child := ctx.NewChild()
		child.Variables = map[string]cty.Value{"each": cty.ObjectVal(map[string]cty.Value{"key": cty.StringVal(k), "value": value})}
		in, err := instance(child, b, b.address()+"["+strconv.Quote(k)+"]", k)
		if err != nil {
			return nil, err
		}
		out = append(out, in)
	}
	return out, nil
}

func instance(ctx *hcl.EvalContext, b block, address, key string) (Instance, error) {
	attrs, err := attributes(ctx, b.body, address, metaArguments)
	if err != nil {
		return Instance{}, err
	}
	in := Instance{Address: address, Name: b.name, Key: key, Attributes: attrs, Blocks: map[string][]map[string]cty.Value{}}
	for _, nested := range b.body.Blocks {
		if nested.Type == "lifecycle" {
			continue
		}
		attrs, err := attributes(ctx, nested.Body, address+"."+nested.Type, nil)
		if err != nil {
			return Instance{}, err
		}
		in.Blocks[nested.Type] = append(in.Blocks[nested.Type], attrs)
	}
	return in, nil
}

// attributes evaluates body's attributes but those named in skip.
func attributes(ctx *hcl.EvalContext, body *hclsyntax.Body, address string, skip []string) (map[string]cty.Value, error) {
	out := map[string]cty.Value{}
	for _, name := range sortedKeys(body.Attributes) {
		if slices.Contains(skip, name) {
			continue
		}
		v, d := body.Attributes[name].Expr.Value(ctx)
		if d.HasErrors() {
			return nil, fmt.Errorf("%w: %s.%s: %w", ErrRoot, address, name, d)
		}
		out[name] = v
	}
	return out, nil
}

// referencedAttributes are the attribute names the root reads of each
// block, by the block's address: <type>.<name>.<attribute>, with or
// without an instance key between the name and the attribute.
func (r Root) referencedAttributes() map[string][]string {
	addresses := map[string]bool{}
	for _, b := range r.blocks {
		addresses[b.address()] = true
	}
	out := map[string][]string{}
	add := func(base hcl.Traversal, rest hcl.Traversal) {
		names := traversalNames(base)
		if len(names) == 0 {
			return
		}
		n := 2
		if names[0] == "data" {
			n = 3
		}
		if len(names) < n {
			return
		}
		address := joinNames(names[:n])
		if !addresses[address] {
			return
		}
		steps := slices.Concat(base[n:], rest)
		if len(steps) > 0 {
			if _, ok := steps[0].(hcl.TraverseIndex); ok {
				steps = steps[1:]
			}
		}
		if len(steps) > 0 {
			if attr, ok := steps[0].(hcl.TraverseAttr); ok && !slices.Contains(out[address], attr.Name) {
				out[address] = append(out[address], attr.Name)
			}
		}
	}
	for _, expr := range r.expressions {
		_ = hclsyntax.VisitAll(expr, func(n hclsyntax.Node) hcl.Diagnostics {
			switch e := n.(type) {
			case *hclsyntax.ScopeTraversalExpr:
				add(e.Traversal, nil)
			case *hclsyntax.RelativeTraversalExpr:
				if index, ok := e.Source.(*hclsyntax.IndexExpr); ok {
					if base, ok := index.Collection.(*hclsyntax.ScopeTraversalExpr); ok {
						add(base.Traversal, e.Traversal)
					}
				}
			}
			return nil
		})
	}
	return out
}

// traversalNames are the root and attribute names a traversal starts
// with, up to its first step of another kind.
func traversalNames(t hcl.Traversal) []string {
	var names []string
	for _, step := range t {
		switch s := step.(type) {
		case hcl.TraverseRoot:
			names = append(names, s.Name)
		case hcl.TraverseAttr:
			names = append(names, s.Name)
		default:
			return names
		}
	}
	return names
}

func joinNames(names []string) string {
	out := names[0]
	for _, n := range names[1:] {
		out += "." + n
	}
	return out
}

// symbols puts each block into ctx: an instance is an object whose every
// attribute is the reference that names it, and a for_each block whose
// keys are not yet known is unknown.
func (r Root) symbols(ctx *hcl.EvalContext, attrs map[string][]string, keys map[string][]string) {
	resources := map[string]map[string]cty.Value{}
	data := map[string]map[string]cty.Value{}
	for _, b := range r.blocks {
		names := slices.Concat(standardAttributes, attrs[b.address()])
		object := func(address string) cty.Value {
			m := map[string]cty.Value{}
			for _, a := range names {
				m[a] = cty.StringVal("${" + address + "." + a + "}")
			}
			return cty.ObjectVal(m)
		}
		v := object(b.address())
		if b.hasForEach {
			k, ok := keys[b.address()]
			v = cty.DynamicVal
			if ok {
				m := map[string]cty.Value{}
				for _, key := range k {
					m[key] = object(b.address() + "[" + strconv.Quote(key) + "]")
				}
				v = cty.ObjectVal(m)
			}
		}
		into := resources
		if b.data {
			into = data
		}
		if into[b.typ] == nil {
			into[b.typ] = map[string]cty.Value{}
		}
		into[b.typ][b.name] = v
	}
	for typ, names := range resources {
		ctx.Variables[typ] = cty.ObjectVal(names)
	}
	sources := map[string]cty.Value{}
	for typ, names := range data {
		sources[typ] = cty.ObjectVal(names)
	}
	ctx.Variables["data"] = cty.ObjectVal(sources)
}

// relyingParties decodes the relying_parties output.
func relyingParties(outputs map[string]cty.Value) ([]RelyingParty, error) {
	v, ok := outputs["relying_parties"]
	if !ok {
		return nil, fmt.Errorf("%w: no relying_parties output", ErrRoot)
	}
	if v.IsNull() || !v.CanIterateElements() || v.Type().IsMapType() || v.Type().IsObjectType() {
		return nil, fmt.Errorf("%w: relying_parties is not a list", ErrRoot)
	}
	var out []RelyingParty
	for i, entry := range v.AsValueSlice() {
		var err error
		s := func(path ...string) string {
			if err != nil {
				return ""
			}
			var got string
			got, err = attribute(entry, path...)
			return got
		}
		var rp RelyingParty
		rp.Cloud, rp.CredentialIssuingPath, rp.WorkerPoolCloud = s("cloud"), s("credential_issuing_path"), s("worker_pool_cloud")
		rp.Name, rp.Expect, rp.Grant, rp.Stack = s("name"), s("expect"), s("grant"), s("stack")
		rp.Value = Value{Locator: s("value", "locator"), SHA256: s("value", "sha256")}
		if err == nil {
			rp.Principal, err = principal(entry)
		}
		if err != nil {
			return nil, fmt.Errorf("%w: relying_parties[%d]: %w", ErrRoot, i, err)
		}
		out = append(out, rp)
	}
	return out, nil
}

// principal decodes an entry's principal: an object of at least one of
// principalAttributes, each a string or null, and no other.
func principal(entry cty.Value) (Principal, error) {
	if entry.IsNull() || !entry.Type().IsObjectType() || !entry.Type().HasAttribute("principal") {
		return Principal{}, fmt.Errorf("%w: it has no principal", errUnfit)
	}
	v := entry.GetAttr("principal")
	if v.IsNull() || !v.Type().IsObjectType() || len(v.Type().AttributeTypes()) == 0 {
		return Principal{}, fmt.Errorf("%w: its principal is not an object of attributes", errUnfit)
	}
	var p Principal
	for _, name := range sortedKeys(v.Type().AttributeTypes()) {
		field, ok := principalAttributes[name]
		if !ok {
			return Principal{}, fmt.Errorf("%w: its principal has the attribute %s, which no cloud's shape names", errUnfit, name)
		}
		s, err := attribute(v, name)
		if err != nil {
			return Principal{}, err
		}
		*field(&p) = s
		p.Attributes = append(p.Attributes, name)
	}
	return p, nil
}

// attribute is the string at path in v; null is empty.
func attribute(v cty.Value, path ...string) (string, error) {
	for _, name := range path {
		if v.IsNull() || !v.Type().IsObjectType() || !v.Type().HasAttribute(name) {
			return "", fmt.Errorf("%w: it has no %s", errUnfit, name)
		}
		v = v.GetAttr(name)
	}
	switch {
	case v.IsNull():
		return "", nil
	case v.Type() != cty.String:
		return "", fmt.Errorf("%w: its %s is not a string", errUnfit, path[len(path)-1])
	}
	return v.AsString(), nil
}

// sha256Func is Terraform's sha256: the lower-case hex SHA-256 of a
// string's UTF-8 bytes.
var sha256Func = function.New(&function.Spec{
	Params: []function.Parameter{{Name: "str", Type: cty.String}},
	Type:   function.StaticReturnType(cty.String),
	Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
		sum := sha256.Sum256([]byte(args[0].AsString()))
		return cty.StringVal(hex.EncodeToString(sum[:])), nil
	},
})

// lengthFunc is Terraform's length: a string's characters, counted as
// Unicode grapheme clusters, an object's attributes, or a collection's
// elements, where cty's takes only a collection.
var lengthFunc = function.New(&function.Spec{
	Params: []function.Parameter{{Name: "value", Type: cty.DynamicPseudoType, AllowDynamicType: true}},
	Type:   function.StaticReturnType(cty.Number),
	Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
		switch v := args[0]; {
		case v.Type() == cty.String:
			return stdlib.Strlen(v) //nolint:wrapcheck // cty names the failure
		case v.Type().IsObjectType() && v.IsKnown() && !v.IsNull():
			return cty.NumberIntVal(int64(len(v.Type().AttributeTypes()))), nil
		}
		return stdlib.Length(args[0]) //nolint:wrapcheck // cty names the failure
	},
})

// lookupFunc is Terraform's lookup, whose default may be null, which
// cty's refuses.
var lookupFunc = function.New(&function.Spec{
	Params: []function.Parameter{
		{Name: "inputMap", Type: cty.DynamicPseudoType},
		{Name: "key", Type: cty.String},
	},
	VarParam: &function.Parameter{Name: "default", Type: cty.DynamicPseudoType, AllowNull: true, AllowDynamicType: true},
	Type:     function.StaticReturnType(cty.DynamicPseudoType),
	Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
		m, key := args[0], args[1].AsString()
		switch {
		case (m.Type().IsMapType() || m.Type().IsObjectType()) && !m.IsNull() && m.AsValueMap()[key] != cty.NilVal:
			return m.AsValueMap()[key], nil
		case len(args) > 2:
			return args[2], nil
		}
		return cty.NilVal, fmt.Errorf("%w: the key %q is not in the map and there is no default", errUnfit, key)
	},
})

// replaceFunc is Terraform's replace: a substring wrapped in slashes is a
// regular expression, whose matches are replaced as Go's
// Regexp.ReplaceAllString replaces them, where cty's replace takes only
// a plain substring.
var replaceFunc = function.New(&function.Spec{
	Params: []function.Parameter{
		{Name: "str", Type: cty.String},
		{Name: "substr", Type: cty.String},
		{Name: "replace", Type: cty.String},
	},
	Type: function.StaticReturnType(cty.String),
	Impl: func(args []cty.Value, _ cty.Type) (cty.Value, error) {
		substr := args[1].AsString()
		if len(substr) > 1 && substr[0] == '/' && substr[len(substr)-1] == '/' {
			return stdlib.RegexReplace(args[0], cty.StringVal(substr[1:len(substr)-1]), args[2]) //nolint:wrapcheck // cty names the failure
		}
		return stdlib.Replace(args[0], args[1], args[2]) //nolint:wrapcheck // cty names the failure
	},
})

// functions are the Terraform functions the relying-party roots call.
func functions() map[string]function.Function {
	return map[string]function.Function{
		"can":        tryfunc.CanFunc,
		"concat":     stdlib.ConcatFunc,
		"join":       stdlib.JoinFunc,
		"jsonencode": stdlib.JSONEncodeFunc,
		"keys":       stdlib.KeysFunc,
		"length":     lengthFunc,
		"lookup":     lookupFunc,
		"lower":      stdlib.LowerFunc,
		"merge":      stdlib.MergeFunc,
		"regex":      stdlib.RegexFunc,
		"replace":    replaceFunc,
		"sha256":     sha256Func,
		"sort":       stdlib.SortFunc,
		"split":      stdlib.SplitFunc,
		"substr":     stdlib.SubstrFunc,
		"timeadd":    stdlib.TimeAddFunc,
		"toset":      stdlib.MakeToFunc(cty.Set(cty.DynamicPseudoType)),
		"trimprefix": stdlib.TrimPrefixFunc,
		"trimsuffix": stdlib.TrimSuffixFunc,
		"values":     stdlib.ValuesFunc,
	}
}
