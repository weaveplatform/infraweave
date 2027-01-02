package specref

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/weaveplatform/infraweave/internal/devtools/apiusage"
)

// shapeReference is a reference whose operations reach every way a schema
// holds another: an array, a reference, allOf, a union, a map, and a type
// that holds itself.
const shapeReference = `openapi: 3.1.0
components:
  requestBodies:
    Create: {content: {application/json: {schema: {$ref: '#/components/schemas/CreateInput'}}}}
  schemas:
    CreateInput:
      properties:
        name: {type: string}
        state: {$ref: '#/components/schemas/State'}
        spaceliftOnly: {type: boolean}
    State: {type: string, enum: [READY, FAILED, GONE], x-graphql-type: State}
    Stack:
      x-graphql-type: Stack
      x-graphql-omitted:
        output: takes arguments; not reachable from an item route
        entity: takes arguments; not reachable from an item route
        lock: served by GET /stacks/{id}/lock
      allOf:
        - $ref: '#/components/schemas/Base'
        - properties:
            state: {$ref: '#/components/schemas/State'}
            vendor: {$ref: '#/components/schemas/Vendor'}
            labels: {additionalProperties: {$ref: '#/components/schemas/Label'}}
            parent: {$ref: '#/components/schemas/Stack'}
            old: {type: string}
    Base: {properties: {id: {type: string}, spaceliftId: {type: string}}}
    Label: {properties: {text: {type: string}}}
    Vendor:
      oneOf: [{$ref: '#/components/schemas/Terraform'}, {$ref: '#/components/schemas/Ansible'}]
    Terraform: {properties: {version: {type: string}}}
    Ansible: {properties: {playbook: {type: string}}}
paths:
  /stacks:
    get:
      operationId: stacks
      responses:
        "200": {content: {application/json: {schema: {type: array, items: {$ref: '#/components/schemas/Stack'}}}}}
        "404": {content: {application/json: {schema: {properties: {refused: {type: string}}}}}}
    post:
      operationId: stackCreate
      requestBody: {$ref: '#/components/requestBodies/Create'}
      responses: {"204": {description: Done.}, "200": {content: {application/json: {schema: {properties: {ok: {type: boolean}}}}}}}
`

const shapeServed = `openapi: 3.1.0
components:
  schemas:
    CreateInput:
      properties:
        name: {type: string}
        state: {$ref: '#/components/schemas/State'}
        own: {type: boolean}
    State: {type: string, enum: [READY, BROKEN, GONE]}
    Stack:
      properties:
        id: {type: string}
        ownId: {type: string}
        state: {$ref: '#/components/schemas/State'}
        vendor: {$ref: '#/components/schemas/Vendor'}
        labels: {additionalProperties: {$ref: '#/components/schemas/Label'}}
        parent: {$ref: '#/components/schemas/Stack'}
        old: {type: string}
        outputs: {type: array, items: {type: string}}
        entity: {$ref: '#/components/schemas/Entity'}
      x-graphql-omitted: {output: takes arguments; outputs serves it}
    Label: {properties: {text: {type: string}}}
    Entity: {properties: {name: {type: string}, kind: {enum: [FILE, DIR]}, origin: {$ref: '#/components/schemas/Origin'}}}
    Origin: {oneOf: [{$ref: '#/components/schemas/Terraform'}, {$ref: '#/components/schemas/Ansible'}]}
    Vendor:
      oneOf: [{$ref: '#/components/schemas/Terraform'}, {$ref: '#/components/schemas/Ansible'}]
    Terraform: {properties: {version: {type: string}}}
    Ansible: {properties: {playbook: {type: string}}}
paths:
  /stacks:
    get:
      operationId: stacks
      responses:
        "200":
          content:
            application/json:
              schema: {properties: {items: {type: array, items: {$ref: '#/components/schemas/Stack'}}, nextCursor: {type: string}}}
    post:
      operationId: stackCreate
      requestBody: {content: {application/json: {schema: {$ref: '#/components/schemas/CreateInput'}}}}
      responses: {"200": {content: {application/json: {schema: {properties: {ok: {type: boolean}}}}}}}
  /stacks/{id}/output:
    get: {operationId: stackOutput}
`

// shapeSchema is the GraphQL schema shapeReference projects: it deprecates
// Stack.old and State.GONE, disables State.FAILED, and holds Stack.output
// and Stack.entity, whose type the projection never reaches.
const shapeSchema = `{"data": {"__schema": {"types": [
  {"kind": "SCALAR", "name": "String"},
  {"kind": "OBJECT", "name": "Stack", "fields": [
    {"name": "id", "type": {"kind": "SCALAR", "name": "String"}},
    {"name": "old", "isDeprecated": true, "type": {"kind": "SCALAR", "name": "String"}},
    {"name": "output", "type": {"kind": "SCALAR", "name": "String"}},
    {"name": "lock", "type": {"kind": "SCALAR", "name": "String"}},
    {"name": "entity", "type": {"kind": "NON_NULL", "ofType": {"kind": "OBJECT", "name": "Entity"}}}]},
  {"kind": "OBJECT", "name": "Entity", "fields": [
    {"name": "name", "type": {"kind": "SCALAR", "name": "String"}},
    {"name": "kind", "type": {"kind": "ENUM", "name": "Kind"}},
    {"name": "origin", "type": {"kind": "UNION", "name": "Origin"}},
    {"name": "stack", "type": {"kind": "OBJECT", "name": "Stack"}}]},
  {"kind": "ENUM", "name": "Kind", "enumValues": [{"name": "FILE"}, {"name": "DIR"}, {"name": "LINK"}]},
  {"kind": "UNION", "name": "Origin", "possibleTypes": [{"kind": "OBJECT", "name": "Terraform"}, {"kind": "OBJECT", "name": "Ansible"}]},
  {"kind": "ENUM", "name": "State", "enumValues": [
    {"name": "READY"}, {"name": "FAILED", "description": "Disabled. Never answered."}, {"name": "GONE", "isDeprecated": true}]}
]}}}`

const (
	shapeRenames = `{"records": [
  {"kind": "identifier", "reference": "spaceliftOnly", "infraweave": "own", "schema": "CreateInput"},
  {"kind": "identifier", "reference": "spaceliftId", "infraweave": "ownId", "schema": "Stack"},
  {"kind": "identifier", "reference": "FAILED", "infraweave": "BROKEN", "schema": "State"}]}`
	shapeSupersessions = `{"records": [
  {"id": "SUP-01", "treatment": "superseded", "fields": ["Label.text"]}]}`
)

func compareShapes(t *testing.T, served string, usage *apiusage.Usage) *ParityReport {
	t.Helper()
	reg, err := ReadParityRegisters([]byte(shapeRenames), []byte(shapeSupersessions), "deploy")
	if err != nil {
		t.Fatal(err)
	}
	r, err := compareParity(ParityInput{
		Reference: []byte(shapeReference), Served: []byte(served), Introspection: []byte(shapeSchema),
		Registers: reg, Usage: usage,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func gapTexts(r *ParityReport) []string {
	out := make([]string, 0, len(r.Gaps))
	for _, g := range r.Gaps {
		text := g.Text()
		if g.Retired {
			text += " (retired)"
		}
		out = append(out, text)
	}
	return out
}

// entityStack is what every case lacks but the one that serves it: a field
// of a type only an omitted field reaches.
const entityStack = "response field Entity.stack (stacks) is not served"

// TestUnitParityMembers removes one member of the served document at a time.
func TestUnitParityMembers(t *testing.T) {
	kinds := "enum value Kind.LINK (stacks) is not served"
	for _, tc := range []struct {
		name string
		edit []string // old and new, in pairs
		want []string
	}{
		{name: "nothing", want: []string{kinds, entityStack}},
		{"everything", []string{"[FILE, DIR]", "[FILE, DIR, LINK]", "name: {type: string}, kind", "name: {type: string}, stack: {$ref: '#/components/schemas/Stack'}, kind"}, []string{}},
		{"request field", []string{"        name: {type: string}\n", ""}, []string{kinds, "request field CreateInput.name (stackCreate) is not served", entityStack}},
		{"renamed request field", []string{"        own: {type: boolean}\n", ""}, []string{kinds, "request field CreateInput.spaceliftOnly (stackCreate) is not served", entityStack}},
		{"response field of an allOf", []string{"        id: {type: string}\n", ""}, []string{kinds, entityStack, "response field Stack.id (stacks) is not served"}},
		{"deprecated field", []string{"        old: {type: string}\n", ""}, []string{kinds, entityStack, "response field Stack.old (stacks) is not served (retired)"}},
		{"field of an inline answer", []string{"{ok: {type: boolean}}", "{}"}, []string{kinds, entityStack, "response field stackCreate.ok (stackCreate) is not served"}},
		{"enum value", []string{"[READY, BROKEN, GONE]", "[BROKEN]"}, []string{
			kinds, "enum value State.GONE (stackCreate and 1 more) is not served (retired)",
			"enum value State.READY (stackCreate and 1 more) is not served", entityStack,
		}},
		{"disabled enum value", []string{"BROKEN", "OTHER"}, []string{kinds, "enum value State.FAILED (stackCreate and 1 more) is not served (retired)", entityStack}},
		{"an enum served as a string", []string{"enum: [READY, BROKEN, GONE]", "format: free"}, []string{kinds, entityStack}},
		{"member of a union", []string{"      oneOf: [{$ref: '#/components/schemas/Terraform'}, {$ref: '#/components/schemas/Ansible'}]", "      oneOf: [{$ref: '#/components/schemas/Terraform'}]"}, []string{kinds, "enum value Vendor.Ansible (stacks) is not served", entityStack}},
		{"field of a union's member", []string{"{playbook: {type: string}}", "{}"}, []string{kinds, "response field Ansible.playbook (stacks) is not served", entityStack}},
		{"a union served as one object", []string{"    Vendor:\n      oneOf: [{$ref: '#/components/schemas/Terraform'}, {$ref: '#/components/schemas/Ansible'}]", "    Vendor: {properties: {version: {type: string}}}"}, []string{kinds, entityStack, "response field Vendor.playbook (stacks) is not served"}},
		{"superseded field of a map's value", []string{"    Label: {properties: {text: {type: string}}}", "    Label: {}"}, []string{kinds, entityStack}},
		{"omitted field no field serves", []string{"        outputs: {type: array, items: {type: string}}\n", ""}, []string{kinds, entityStack, "response field Stack.output (stacks) is not served"}},
		{"omitted field an operation serves", []string{"outputs serves it", "stackOutput serves it"}, []string{kinds, entityStack}},
		{"omitted field a route serves", []string{"takes arguments; outputs serves it", "'served by GET /stacks/{id}/output'"}, []string{kinds, entityStack}},
		{"omitted field a route does not serve", []string{"takes arguments; outputs serves it", "'served by GET /elsewhere'"}, []string{kinds, entityStack, "response field Stack.output (stacks) is not served"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			served := shapeServed
			for i := 0; i < len(tc.edit); i += 2 {
				if !strings.Contains(served, tc.edit[i]) {
					t.Fatalf("the fixture lacks %q", tc.edit[i])
				}
				served = strings.Replace(served, tc.edit[i], tc.edit[i+1], 1)
			}
			if d := cmp.Diff(tc.want, gapTexts(compareShapes(t, served, nil))); d != "" {
				t.Errorf("gaps (-want +got):\n%s", d)
			}
		})
	}
}

// TestUnitParityUsage proves what product code does with the served document
// counts: an operation with no handler is missing, and a field nothing sets
// is a gap, unless a baseline entry says why it is constant.
func TestUnitParityUsage(t *testing.T) {
	served := strings.Replace(shapeServed, "takes arguments; outputs serves it", "takes arguments; stackOutput serves it", 1)
	r := compareShapes(t, served, &apiusage.Usage{
		Handled: map[string]bool{"stacks": true, "stackCreate": false, "stackOutput": false},
		Unset: []apiusage.Unset{
			{Type: "Stack", Field: "old", Operations: []string{"stacks"}},
			{Type: "Stack", Field: "outputs", Value: "[]", Operations: []string{"stacks"}},
			{Type: "Elsewhere", Field: "id", Operations: []string{"elsewhere"}},
		},
	})
	op, _ := r.Operation("stackCreate")
	if op.Outcome != OutcomeMissing || !op.Unhandled || op.Served == nil {
		t.Errorf("an operation with no handler is %+v", op)
	}
	want := []string{
		"enum value Kind.LINK (stacks) is not served",
		"operation stackOutput is not served",
		entityStack,
		"response field Stack.output (stacks) is not served",
		"response field Stack.old (stacks) is set by no code (retired)",
		"response field Stack.outputs (stacks) is only ever []",
	}
	if d := cmp.Diff(want, gapTexts(r)); d != "" {
		t.Errorf("gaps (-want +got):\n%s", d)
	}
	if text := r.Text() + r.Listing(); !strings.Contains(text, "POST /stacks, served without a handler") ||
		!strings.Contains(text, "lack 0 request fields, 2 response fields and 1 enum values; 2 response fields have no value") {
		t.Errorf("text:\n%s", text)
	}

	b := r.Baseline(nil)
	if len(b.Accepted) != 2 {
		t.Fatalf("a first baseline is %+v", b.Accepted)
	}
	b.group("").Reason = "P18b"
	b.group("P18b").UnsetFields = nil
	b.Constant = map[string]string{"Stack.outputs": "It holds none."}
	if d := r.Diff(b, parityReasons(t)); !d.Clean() {
		t.Errorf("the baseline: %s", d.Text())
	}
	if d := cmp.Diff(b, r.Baseline(b)); d != "" {
		t.Errorf("a rewrite changes a baseline that holds (-want +got):\n%s", d)
	}
	b.Constant["Stack.outputs"] = ""
	if d := r.Diff(b, parityReasons(t)); len(d.Refusals) != 1 || !strings.Contains(d.Refusals[0], "nothing says why") {
		t.Errorf("a constant field without a reason: %s", d.Text())
	}
	d := r.Diff(&ParityBaseline{}, parityReasons(t))
	for _, want := range []string{
		"stackOutput is served without a handler, and the baseline does not list it",
		Untagged + ": stackCreate (POST /stacks) is served without a handler, and the baseline does not list it",
		"response field Stack.outputs (stacks) is only ever [], and the baseline does not list it",
	} {
		if !strings.Contains(d.Text(), "regression: "+want+"\n") {
			t.Errorf("an empty baseline lacks %q:\n%s", want, d.Text())
		}
	}
}

// TestUnitShapeNullableReference checks that a reference that may be null has
// the fields of the schema it refers to, rather than being a union of them
// and nothing, in an answer and in a field alike.
func TestUnitShapeNullableReference(t *testing.T) {
	doc, err := readSpec([]byte(`openapi: 3.1.0
components:
  schemas:
    Plan: {type: object, properties: {name: {type: string}}}
`))
	if err != nil {
		t.Fatal(err)
	}
	ref := ymap{"$ref": "#/components/schemas/Plan"}
	null := ymap{"type": "null"}
	for _, kind := range []string{"oneOf", "anyOf"} {
		got := doc.shape(ymap{kind: []any{ref, null}})
		if got.name != "Plan" || got.props["name"] == nil || len(got.variants) != 0 {
			t.Errorf("%s: shape = %+v, want Plan's", kind, got)
		}
		union := doc.shape(ymap{kind: []any{ref, ymap{"type": "string"}, null}})
		if len(union.variants) != 2 {
			t.Errorf("%s: a union that may be null has %d variants, want 2", kind, len(union.variants))
		}
	}
}
