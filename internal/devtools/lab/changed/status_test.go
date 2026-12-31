package changed_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/changed"
)

const statusContext = "cloud/aws/object-storage-drivers"

// node is one commit of main's history as the GraphQL query returns it.
func node(oid, state string) string {
	if state == "" {
		return fmt.Sprintf(`{"oid": %q, "url": "https://example.test/commit/%s", "status": null}`, oid, oid)
	}
	return fmt.Sprintf(`{"oid": %q, "url": "https://example.test/commit/%s", "status": {"contexts": [
		{"context": "ci/other", "state": "SUCCESS"}, {"context": %q, "state": %q}]}}`, oid, oid, statusContext, state)
}

func page(next string, nodes ...string) string {
	info := `{"hasNextPage": false, "endCursor": ""}`
	if next != "" {
		info = fmt.Sprintf(`{"hasNextPage": true, "endCursor": %q}`, next)
	}
	return `{"data": {"repository": {"ref": {"target": {"history": {"pageInfo": ` + info + `, "nodes": [` + strings.Join(nodes, ",") + `]}}}}}}`
}

// history answers each graphql query with the page its cursor names, and
// records the queries.
type history struct {
	pages map[string]string
	err   error
	calls []string
}

func (h *history) gh(_ context.Context, args ...string) ([]byte, error) {
	h.calls = append(h.calls, strings.Join(args, " "))
	if h.err != nil {
		return nil, h.err
	}
	after := ""
	if v, ok := strings.CutPrefix(args[len(args)-1], "after="); ok {
		after = v
	}
	p, ok := h.pages[after]
	if !ok {
		return nil, fmt.Errorf("unexpected cursor %q", after)
	}
	return []byte(p), nil
}

func TestUnitTheLastPassIsTheNewestCommitWhoseStatusSucceeded(t *testing.T) {
	h := &history{pages: map[string]string{
		"":   page("c1", node("a1", ""), node("a2", "failure"), node("a3", "pending")),
		"c1": page("", node("b1", "success"), node("b2", "success")),
	}}
	pass, err := changed.LastPassByStatus(t.Context(), h.gh, statusContext)
	if err != nil || pass == nil || pass.Commit != "b1" || pass.URL != "https://example.test/commit/b1" || pass.Run != 0 {
		t.Fatalf("LastPassByStatus = %+v, %v; want b1, the newest commit whose status succeeded", pass, err)
	}
	if query, fields, _ := strings.Cut(h.calls[0], " -F "); strings.Contains(query, "{owner}") || fields != "owner={owner} -F name={repo}" {
		t.Errorf("the first query %q; want the repository in fields, where gh fills in its placeholders, and none in the query", h.calls[0])
	}
	if len(h.calls) != 2 || !strings.Contains(h.calls[0], "history(first: 100") || !strings.HasSuffix(h.calls[1], "-f after=c1") {
		t.Errorf("queries %q; want one for each 100 commits, the second after the first's cursor", h.calls)
	}

	var out bytes.Buffer
	s := changed.Settings{StatusContext: statusContext, Paths: []string{"deploy/"}}
	w := passing()
	tools := w.tools()
	tools.GH = h.gh
	d, err := changed.Run(t.Context(), s, tools)
	if err != nil || d.Run || d.Pass == nil || d.Pass.Commit != "b1" {
		t.Fatalf("Run = %+v, %v; want nothing to run since b1", d, err)
	}
	if err := changed.Write(&out, s.StatusContext, d); err != nil || !strings.Contains(out.String(), "**"+statusContext+"** has nothing to run") {
		t.Errorf("Write = %q, %v", out.String(), err)
	}
	w.changed = []string{"deploy/aws/main.tf"}
	d, err = changed.Run(t.Context(), s, tools)
	if err != nil || !d.Run || d.Pass == nil || d.Pass.Commit != "b1" {
		t.Errorf("a changed input since b1: %+v, %v", d, err)
	}
}

func TestUnitNoSuccessfulStatusCountsAsAChange(t *testing.T) {
	s := changed.Settings{StatusContext: statusContext, Paths: []string{"deploy/"}}
	run := func(h *history) changed.Decision {
		t.Helper()
		tools := passing().tools()
		tools.GH = h.gh
		d, err := changed.Run(t.Context(), s, tools)
		if err != nil || !d.Run || d.Pass != nil || len(d.Reasons) != 1 {
			t.Fatalf("Run = %+v, %v; want a run with no pass", d, err)
		}
		return d
	}

	// Three pages are the 300 newest commits; a success on a fourth is never read.
	h := &history{pages: map[string]string{
		"":   page("c1", node("a1", "failure")),
		"c1": page("c2", node("a2", "")),
		"c2": page("c3", node("a3", "error")),
		"c3": page("", node("a4", "success")),
	}}
	d := run(h)
	if len(h.calls) != 3 || !strings.Contains(d.Reasons[0], "none of the newest 300 commits of main has status "+statusContext) {
		t.Errorf("window: %d queries, reasons %q", len(h.calls), d.Reasons)
	}

	run(&history{pages: map[string]string{"": page("", node("a1", "failure"))}})
	if d := run(&history{err: errFake}); !strings.Contains(d.Reasons[0], "its last pass could not be found") {
		t.Errorf("gh fails: %q", d.Reasons)
	}
	for name, body := range map[string]string{
		"not json":  "{",
		"no branch": `{"data": {"repository": {"ref": null}}}`,
	} {
		if d := run(&history{pages: map[string]string{"": body}}); !strings.Contains(d.Reasons[0], "its last pass could not be found") {
			t.Errorf("%s: %q", name, d.Reasons)
		}
	}
}

func TestUnitStatusContextAndJobAreExclusive(t *testing.T) {
	for name, s := range map[string]changed.Settings{
		"job":      {StatusContext: statusContext, Workflow: "", Job: "postgres-next", Paths: []string{"a/"}},
		"workflow": {StatusContext: statusContext, Workflow: "nightly.yml", Paths: []string{"a/"}},
		"inputs":   {StatusContext: statusContext, Inputs: "inputs.json"},
	} {
		w := passing()
		cmd := changed.NewCommand(func(*cobra.Command) (changed.Settings, error) { return s, nil }, w.tools())
		cmd.SetArgs(nil)
		cmd.SetOut(&bytes.Buffer{})
		if err := cmd.ExecuteContext(t.Context()); !errors.Is(err, changed.ErrSettings) || !strings.Contains(err.Error(), "--status-context") {
			t.Errorf("--status-context with %s = %v; want a refusal", name, err)
		}
		if len(w.ghCalls) != 0 {
			t.Errorf("--status-context with %s read %q", name, w.ghCalls)
		}
	}
	// A status context with nothing it covers names no input to compare.
	if _, err := changed.Run(t.Context(), changed.Settings{StatusContext: statusContext}, passing().tools()); !errors.Is(err, changed.ErrSettings) ||
		!strings.Contains(err.Error(), statusContext) {
		t.Errorf("no inputs: %v", err)
	}
}

func TestUnitChangedDescribesItsStatusContextFlag(t *testing.T) {
	cmd := changed.NewCommand(func(*cobra.Command) (changed.Settings, error) { return changed.Settings{}, nil }, passing().tools())
	f := cmd.Flags().Lookup("status-context")
	if f == nil || !strings.Contains(f.Usage, "--workflow") || !strings.Contains(f.Usage, "300") {
		t.Errorf("--status-context = %+v", f)
	}
}
