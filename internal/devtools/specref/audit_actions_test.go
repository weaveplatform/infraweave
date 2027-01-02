package specref

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	refgen "github.com/weaveplatform/infraweave/test/specref"
)

const auditedSpec = `
paths:
  /hooks:
    get: {operationId: hooks}
    post:
      operationId: hookCreate
      x-infraweave-audit-action: vcs_hook.create
      x-infraweave-audit-resource-type: HOOK
      x-infraweave-audit-event-type: CREATE
      requestBody:
        content:
          application/json:
            schema: {$ref: '#/components/schemas/Hook'}
  /hooks/batch:
    post:
      operationId: hookBatchCreate
      x-infraweave-audit-action: vcs_hook.create
      x-infraweave-audit-resource-type: HOOK
      x-infraweave-audit-event-type: CREATE
  /hooks/search:
    post: {operationId: searchHooks, x-infraweave-audit-action: none}
components:
  schemas:
    Hook:
      allOf:
      - properties:
          secret: {type: [string, 'null'], writeOnly: true}
          headers:
            type: object
            additionalProperties: {$ref: '#/components/schemas/Header'}
          open: {type: object, additionalProperties: true}
      - properties:
          next: {$ref: '#/components/schemas/Hook'}
          elements:
            items:
              properties:
                value: {type: string}
                writeOnly: {type: boolean}
    Header:
      properties:
        value: {type: string, writeOnly: true}
`

// TestUnitAuditActionsNameSecrets finds the secrets a request holds behind
// references, lists, maps and a schema that holds itself.
func TestUnitAuditActionsNameSecrets(t *testing.T) {
	dir := t.TempDir()
	spec, out := filepath.Join(dir, "spec.yaml"), filepath.Join(dir, "out.go")
	if err := os.WriteFile(spec, []byte(auditedSpec), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := AuditActionsFile(spec, out, true); !errors.Is(err, refgen.ErrDrift) {
		t.Errorf("a missing file checks as %v", err)
	}
	if err := AuditActionsFile(spec, out, false); err != nil {
		t.Fatal(err)
	}
	if err := AuditActionsFile(spec, out, true); err != nil {
		t.Errorf("a fresh file: %v", err)
	}
	got, err := GenerateAuditActions([]byte(auditedSpec))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`VCSHookCreate = "vcs_hook.create"`,
		`"HookBatchCreate": VCSHookCreate,`,
		`VCSHookCreate: {"HOOK", "CREATE"},`,
		"VCSHookCreate: {\n" +
			"\t\t{path: []string{\"elements\", \"*\", \"value\"}, element: true},\n" +
			"\t\t{path: []string{\"headers\", \"*\", \"value\"}},\n" +
			"\t\t{path: []string{\"secret\"}},\n\t},",
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("no %s in\n%s", want, got)
		}
	}
}

func TestUnitAuditActionsRefuse(t *testing.T) {
	for name, edit := range map[string][2]string{
		"no action":       {"      x-infraweave-audit-action: vcs_hook.create\n", ""},
		"a malformed one": {"vcs_hook.create", "VCSHook.create"},
		"two effects":     {"CREATE\n  /hooks/s", "UPDATE\n  /hooks/s"},
		"a lost schema":   {"schemas/Header", "schemas/Gone"},
	} {
		_, err := GenerateAuditActions([]byte(strings.Replace(auditedSpec, edit[0], edit[1], 1)))
		if !errors.Is(err, ErrAuditActions) || !strings.Contains(err.Error(), "hookCreate") {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := GenerateAuditActions([]byte("\t")); err == nil {
		t.Error("a document that is no YAML was read")
	}
	if err := AuditActionsFile(filepath.Join(t.TempDir(), "none"), "", false); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a missing document: %v", err)
	}
}
