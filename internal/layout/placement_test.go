package layout

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// A construct stands for a rule that belongs in core. The checks are
// syntactic: a transaction is a call of platform/tx's Do, an authority check a
// call of a method named Authorize, and an HTTP answer a use of
// platform/httpkit/problem.
type construct string

const (
	transaction construct = "opens a transaction"
	authority   construct = "checks authority"
	answer      construct = "shapes an HTTP answer"
)

// placement is a construct found outside core and why it may be there.
type placement struct {
	file  string
	found construct
	why   string
}

// settled are constructs that decide nothing where they stand.
var settled = []placement{
	{"internal/access/domain.go", answer, "a domain that is not constructed answers 501 on its routes, so the routes the controls know of exist"},
	{"internal/events/domain.go", transaction, "hands the core services the transaction they each run their steps in"},
	{"internal/events/domain.go", authority, "answers whether the inbox's reader is an account admin; the inbox decides what that shows"},
	{"internal/features/domain.go", transaction, "hands the entitlement service the transaction it runs its steps in"},
}

// unsettled are rules that still stand outside core, each with what moves it.
// The list only shrinks: an entry that no longer matches fails.
var unsettled = slices.Concat(
	[]placement{{"internal/vcs/domain_failures.go", transaction, "the report of a failed job"}},
	unsettledStores("access", "who may sign in, enter an account and hold a role", "account_entry", "apikeys", "authorization_scheme", "authz",
		"bindings", "chat", "keys", "linking", "login", "login_policy_changes", "managedusers", "oauth", "oauth_admission", "oidc_signin",
		"organizations", "orgadmin", "roles", "security_keys", "sessions", "settings", "spaces", "terraform_login"),
	unsettledStores("features", "what a tier, a grant and a preview change", "operator", "postgres", "previews"),
	unsettledStores("registry", "what sharing a module changes", "shares"),
	unsettledStores("stacks", "what saving and deleting a stack change", "postgres"),
)

func unsettledStores(domain, why string, files ...string) []placement {
	out := make([]placement, len(files))
	for i, f := range files {
		out[i] = placement{path.Join("internal", domain, "adapters/postgres", f+".go"), transaction, why}
	}
	return out
}

// constructs are the constructs f holds, in order and each once.
func constructs(f *ast.File) []construct {
	names := map[string]string{}
	for _, spec := range f.Imports {
		p, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		name := path.Base(p)
		if spec.Name != nil {
			name = spec.Name.Name
		}
		names[name] = strings.TrimPrefix(p, modulePath+"/internal/")
	}
	found := map[construct]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		pkg := ""
		if x, ok := sel.X.(*ast.Ident); ok {
			pkg = names[x.Name]
		}
		found[transaction] = found[transaction] || pkg == "platform/tx" && sel.Sel.Name == "Do"
		found[answer] = found[answer] || pkg == "platform/httpkit/problem"
		found[authority] = found[authority] || pkg == "" && sel.Sel.Name == "Authorize"
		return true
	})
	return slices.DeleteFunc([]construct{transaction, authority, answer}, func(c construct) bool { return !found[c] })
}

// placementProblems finds the constructs in each domain's root, and the
// transactions in its adapters, that no entry of allowed covers, and the
// entries that cover none.
func placementProblems(repo fs.FS, domains []string, allowed []placement) []string {
	var out []string
	used := make([]bool, len(allowed))
	for _, d := range domains {
		root := path.Join("internal", d)
		err := walkGo(repo, []string{root}, func(p string) error {
			inAdapters := under(p, path.Join(root, "adapters"))
			if strings.HasSuffix(p, "_test.go") || testSupport(path.Dir(relative(p))) || path.Dir(p) != root && !inAdapters {
				return nil
			}
			src, err := fs.ReadFile(repo, p)
			if err != nil {
				return err
			}
			f, err := parser.ParseFile(token.NewFileSet(), p, src, parser.SkipObjectResolution)
			if err != nil {
				out = append(out, err.Error())
				return nil
			}
			for _, c := range constructs(f) {
				if inAdapters && c != transaction {
					continue
				}
				covered := false
				for i, a := range allowed {
					if a.file == p && a.found == c {
						used[i], covered = true, true
					}
				}
				if !covered {
					out = append(out, fmt.Sprintf("%s %s; that belongs in %s/core", p, c, root))
				}
			}
			return nil
		})
		if err != nil {
			out = append(out, err.Error())
		}
	}
	for i, a := range allowed {
		if !used[i] {
			out = append(out, fmt.Sprintf("%s no longer %s; remove its entry", a.file, a.found))
		}
		if a.why == "" {
			out = append(out, fmt.Sprintf("the entry for %s, which %s, gives no reason", a.file, a.found))
		}
	}
	slices.Sort(out)
	return out
}

func TestUnitRulesStandInCore(t *testing.T) {
	for _, p := range placementProblems(repofiles.FS(t, "."), Domains(), slices.Concat(settled, unsettled)) {
		t.Error(p)
	}
}

func TestUnitRulesStandInCoreDetects(t *testing.T) {
	const imports = "package x\n\nimport (\n\t\"" + modulePath + "/internal/platform/tx\"\n\th \"" +
		modulePath + "/internal/platform/httpkit/problem\"\n\t\"example.com/other\"\n)\n\n"
	file := func(body string) *fstest.MapFile {
		return &fstest.MapFile{Data: []byte(imports + "func f() {\n" + body + "\n}\n")}
	}
	every := file("tx.Do(nil)\nh.Write(nil)\nd.Authz.Authorize(nil)")
	repo := fstest.MapFS{
		"internal/runs/domain.go":                        every,
		"internal/runs/domain_test.go":                   every,
		"internal/runs/bind_a.go":                        file("other.Do(nil)\ntx.Options()\nd.tx.Do(nil)"),
		"internal/runs/bind_b.go":                        file("tx.Do(nil)"),
		"internal/runs/core/trigger/trigger.go":          every,
		"internal/runs/adapters/http/http.go":            file("h.Write(nil)\nd.Authorize(nil)"),
		"internal/runs/adapters/postgres/postgres.go":    every,
		"internal/runs/adapters/storetest/kit.go":        every,
		"internal/runs/adapters/postgres/broken/file.go": {Data: []byte("packag x\n")},
	}
	got := placementProblems(repo, []string{"runs", "vcs"}, []placement{
		{"internal/runs/bind_b.go", transaction, "covered"},
		{"internal/runs/bind_b.go", answer, ""},
	})
	want := []string{
		"internal/runs/adapters/postgres/broken/file.go:1:1: expected 'package', found packag",
		"internal/runs/adapters/postgres/postgres.go opens a transaction; that belongs in internal/runs/core",
		"internal/runs/bind_b.go no longer shapes an HTTP answer; remove its entry",
		"internal/runs/domain.go checks authority; that belongs in internal/runs/core",
		"internal/runs/domain.go opens a transaction; that belongs in internal/runs/core",
		"internal/runs/domain.go shapes an HTTP answer; that belongs in internal/runs/core",
		"internal/vcs: open internal/vcs: file does not exist",
		"the entry for internal/runs/bind_b.go, which shapes an HTTP answer, gives no reason",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}
