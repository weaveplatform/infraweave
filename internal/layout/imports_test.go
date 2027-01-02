package layout

import (
	"fmt"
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

// modulePath is the module whose layout these tests hold.
const modulePath = "github.com/weaveplatform/infraweave"

// shared are the directories under internal/ beside the domains.
var shared = []string{"agent", "app", "ctl", "devtools", "gateway", "iac", "kernel", "layout", "platform"}

const (
	graphSDK = "github.com/microsoftgraph/msgraph-sdk-go"
	pgx      = "github.com/jackc/pgx"
	// workerCommand is the file that registers the worker's commands. Its
	// package is the server binary's, so it is judged by its own path.
	workerCommand = "cmd/infraweave/agent.go"
)

// edge is one import. from is the importing package and to the imported one,
// each relative to internal/ when it is there ("runs/core/trigger") and to the
// module otherwise ("test/deps"); an import of another module keeps its full
// path. test tells whether the importing file is a _test.go file.
type edge struct {
	from, to string
	test     bool
}

// rule is one import rule. decide reports whether the rule applies to an
// import and, when it does, whether it allows it.
type rule struct {
	name   string
	text   string
	decide func(e edge) (applies, ok bool)
}

// rules are tried in order and the first that applies decides, so a rule that
// makes an exception stands before the one it is excepted from. An import no
// rule applies to is allowed.
//
// ref: decision 0004
var rules = []rule{
	{
		name:   "own-package",
		text:   "a package's external tests import it",
		decide: func(e edge) (bool, bool) { return e.from == e.to, true },
	},
	{
		// The SDK is large, and everything that links it takes a minute
		// longer to build.
		name: "graph-sdk",
		text: "Microsoft's Graph SDK is reached through test/lab/chatlive/msgraph alone",
		decide: func(e edge) (bool, bool) {
			return strings.HasPrefix(e.to, graphSDK), under(e.from, "test/lab/chatlive/msgraph")
		},
	},
	{
		name:   "no-database",
		text:   "agent and iac run on worker hosts and never link the database driver",
		decide: func(e edge) (bool, bool) { return (worker(e.from) || under(e.from, "iac")) && under(e.to, pgx), false },
	},
	{
		name: "api",
		text: "a domain's api imports the standard library, kernel and platform/outbox alone",
		decide: func(e edge) (bool, bool) {
			return isAPI(e.from), under(e.to, "kernel") || e.to == "platform/outbox" ||
				e.test && under(e.to, "platform/testkit")
		},
	},
	{
		name:   "other-modules",
		text:   "any other package may import other modules",
		decide: func(e edge) (bool, bool) { return external(e.to), true },
	},
	{
		name:   "layout",
		text:   "layout is read by internal/app's schema tests alone",
		decide: func(e edge) (bool, bool) { return under(e.to, "layout"), e.test && e.from == "app" },
	},
	{
		name: "devtools",
		text: "devtools is imported by tools and by api's tests alone",
		decide: func(e edge) (bool, bool) {
			return under(e.to, "devtools"), underAny(e.from, "devtools", "tools") || e.test && e.from == "api"
		},
	},
	{
		// The suite's root registers every area, so an area that imported
		// another, or a harness that imported one, would tie them together.
		name: "acceptance",
		text: "the acceptance suite is imported only within itself, and its areas only by its root",
		decide: func(e edge) (bool, bool) {
			return under(e.to, "test/acceptance"), under(e.from, "test/acceptance") &&
				(e.from == "test/acceptance" || !under(e.to, "test/acceptance/internal/steps"))
		},
	},
	{
		name:   "repofiles",
		text:   "platform/testkit/repofiles serves the tests of every package and imports none",
		decide: func(e edge) (bool, bool) { return under(e.from, "platform/testkit/repofiles"), false },
	},
	{
		name: "test-specs",
		text: "test/specref and test/openapibundle serve the acceptance suite and devtools alike and import no package of the product",
		decide: func(e edge) (bool, bool) {
			return underAny(e.from, "test/specref", "test/openapibundle"),
				!underInternal(e.to) || e.test && under(e.to, "platform/testkit")
		},
	},
	{
		name:   "test-deps",
		text:   "test/deps serves test/lab and never imports it",
		decide: func(e edge) (bool, bool) { return under(e.from, "test/deps") && under(e.to, "test/lab"), false },
	},
	{
		name: "lab-tests",
		text: "test/lab is shared by the acceptance harness and the lab and imports of the product only platform/testkit, and platform/private for its owner-only files",
		decide: func(e edge) (bool, bool) {
			private := e.to == "platform/private" && underAny(e.from, "test/lab/githubapp", "test/lab/vcslive")
			return under(e.from, "test/lab") && underInternal(e.to), private || under(e.to, "platform/testkit")
		},
	},
	{
		name: "lab",
		text: "the lab imports of test/ only buildinputs, deps, lab, and the fakes of Slack and Teams",
		decide: func(e edge) (bool, bool) {
			return under(e.from, "devtools/lab") && under(e.to, "test"),
				underAny(e.to, "test/buildinputs", "test/deps", "test/lab", "test/slackapi", "test/teamsapi")
		},
	},
	{
		name: "test-support",
		text: "test/ and platform/testkit are imported only by tests, test support and developer tools",
		decide: func(e edge) (bool, bool) {
			return underAny(e.to, "test", "platform/testkit"), e.test || testSupport(e.from)
		},
	},
	{
		name:   "public",
		text:   "pkg is public and cannot expose internal/",
		decide: func(e edge) (bool, bool) { return under(e.from, "pkg"), under(e.to, "pkg") },
	},
	{
		// agent may import all of iac, so an iac package that reached past
		// kernel would carry that import into the agent unseen.
		name:   "iac",
		text:   "iac is pure, so the agent can link it, and imports only kernel",
		decide: func(e edge) (bool, bool) { return under(e.from, "iac"), underAny(e.to, "iac", "kernel") },
	},
	{
		name: "agent",
		text: "the worker runs on customer hosts and imports only agent, iac, kernel and the platform packages listed for it",
		decide: func(e edge) (bool, bool) {
			fakes := e.test && underAny(e.from, "agent/cloudauth", "agent/workeridentity") && slices.Contains(cloudFakes, e.to)
			return worker(e.from), underAny(e.to, "agent", "iac", "kernel") ||
				slices.Contains(workerPlatform, e.to) || fakes
		},
	},
	{
		name: "ctl",
		text: "infraweavectl is a client: it reaches the server only through pkg/sdk, not the generated clients",
		decide: func(e edge) (bool, bool) {
			return underAny(e.from, "ctl", "cmd/infraweavectl"),
				underAny(e.to, "ctl", "pkg/sdk", "platform/buildinfo", "platform/private")
		},
	},
	{
		name:   "kernel",
		text:   "kernel imports only kernel",
		decide: func(e edge) (bool, bool) { return under(e.from, "kernel"), under(e.to, "kernel") },
	},
	{
		name: "platform",
		text: "platform imports only platform, kernel and iac",
		decide: func(e edge) (bool, bool) {
			return under(e.from, "platform"), underAny(e.to, "platform", "kernel", "iac") ||
				e.test && under(e.to, "pkg/sdk")
		},
	},
	{
		name: "gateway",
		text: "gateway imports only gateway, kernel and platform",
		decide: func(e edge) (bool, bool) {
			return under(e.from, "gateway"), underAny(e.to, "gateway", "kernel", "platform")
		},
	},
	{
		name: "constructor",
		text: "only internal/app and cmd construct a domain; a domain's test kit may construct its own",
		decide: func(e edge) (bool, bool) {
			d := domainOf(e.to)
			return d != "" && e.to == d, underAny(e.from, "app", "cmd") || e.from == d+"/"+d+"test" ||
				excepted(e)
		},
	},
	{
		name: "core",
		text: "a domain's core never imports its adapters",
		decide: func(e edge) (bool, bool) {
			d := domainOf(e.from)
			return d != "" && under(e.from, d+"/core") && under(e.to, d+"/adapters"), false
		},
	},
	{
		name: "own-domain",
		text: "a domain may import its own packages, kernel and platform",
		decide: func(e edge) (bool, bool) {
			d := domainOf(e.from)
			return d != "" && underAny(e.to, d, "kernel", "platform"), true
		},
	},
	{
		name: "declared-graph",
		text: "a domain imports another only through its api, and only as the declared graph in graph.go allows",
		decide: func(e edge) (bool, bool) {
			d, other := domainOf(e.from), domainOf(e.to)
			return d != "" && other != "", isAPI(e.to) && slices.Contains(graph[d].APIs, other)
		},
	},
	{
		name: "domain",
		text: "a domain imports nothing else, and iac only as the declared graph in graph.go allows",
		decide: func(e edge) (bool, bool) {
			return domainOf(e.from) != "", under(e.to, "iac") && graph[domainOf(e.from)].IaC
		},
	},
	{
		name: "domain-internals",
		text: "outside a domain, only tests, test support and developer tools reach past its api, and only to its fakes and test kits",
		decide: func(e edge) (bool, bool) {
			reader := e.test || testSupport(e.from)
			return domainOf(e.to) != "" && !isAPI(e.to), reader && testSupport(e.to) || excepted(e)
		},
	},
	{
		name:   "app",
		text:   "app wires the server and is imported only by cmd and the lab",
		decide: func(e edge) (bool, bool) { return under(e.to, "app"), underAny(e.from, "app", "cmd", "devtools/lab") },
	},
}

// workerPlatform are the platform packages that run on worker hosts.
var workerPlatform = []string{
	"platform/buildinfo", "platform/observe", "platform/rego", "platform/runnerimages",
	"platform/httpkit/serve", "platform/seal", "platform/expr", "platform/mask",
}

// cloudFakes enforce trust as the clouds do, so the worker's tests assume
// roles and exchange identities against them.
var cloudFakes = []string{
	"cloud/adapters/aws/awsfake", "cloud/adapters/azure/entrafake",
	"cloud/adapters/gcp/gcpfake", "cloud/adapters/hostidentity/identityfake",
}

// exception is one import from outside a domain that the rules would refuse.
type exception struct{ from, to, reason string }

// exceptions are permanent. One that no import uses fails TestUnitImports.
var exceptions = []exception{
	{
		"devtools/lab/password", "access",
		"the test verifies the break-glass hash the lab prints with the verifier that will read it",
	},
	{
		"devtools/dataview", "features/core/catalogue",
		"the test compares the tiers in the data view with the server's",
	},
	{
		"devtools/lab/onboard", "features/core/catalogue",
		"the test compares the tiers the lab grants with the server's",
	},
	{
		"test/acceptance/internal/steps/registry", "registry/adapters/protocol/filetoken",
		"the steps open and forge a download's token, whose format no api publishes",
	},
}

func excepted(e edge) bool {
	return slices.ContainsFunc(exceptions, func(x exception) bool {
		return x.from == e.from && x.to == e.to && (e.test || under(e.from, "test"))
	})
}

// judge is the first rule that applies to e, or nil, and whether e is allowed.
func judge(e edge) (*rule, bool) {
	for i := range rules {
		if applies, ok := rules[i].decide(e); applies {
			return &rules[i], ok
		}
	}
	return nil, true
}

func under(p, dir string) bool { return p == dir || strings.HasPrefix(p, dir+"/") }

func underAny(p string, dirs ...string) bool {
	return slices.ContainsFunc(dirs, func(dir string) bool { return under(p, dir) })
}

func worker(p string) bool { return underAny(p, "agent", "cmd/infraweave-agent", workerCommand) }

// domainOf is the domain p lies in, or "".
func domainOf(p string) string {
	top, _, _ := strings.Cut(p, "/")
	if _, ok := graph[top]; ok {
		return top
	}
	return ""
}

func isAPI(p string) bool {
	d := domainOf(p)
	return d != "" && under(p, d+"/api")
}

// external reports whether p is a package of another module: only those have
// a dot in their first element.
func external(p string) bool {
	top, _, _ := strings.Cut(p, "/")
	return strings.Contains(top, ".")
}

func underInternal(p string) bool { return domainOf(p) != "" || underAny(p, shared...) }

// testSupport reports whether p is a package only tests and developer tools
// link: a fake, a test kit, or one of their trees.
func testSupport(p string) bool {
	if underAny(p, "test", "tools", "devtools", "platform/testkit") {
		return true
	}
	return slices.ContainsFunc(strings.Split(p, "/"), func(e string) bool {
		return strings.HasSuffix(e, "test") || strings.HasSuffix(e, "fake")
	})
}

// relative is p, a path in the module, as the rules name it.
func relative(p string) string { return strings.TrimPrefix(p, "internal/") }

// goRoots are the module's directories that hold Go packages.
var goRoots = []string{"api", "cmd", "internal", "pkg", "test", "tools"}

// walkGo calls fn for each Go file below the roots that exist in repo, leaving
// out testdata, hidden directories and nested modules, none of which is part
// of the module.
func walkGo(repo fs.FS, roots []string, fn func(p string) error) error {
	for _, root := range roots {
		if _, err := fs.Stat(repo, root); err != nil {
			return fmt.Errorf("%s: %w", root, err)
		}
		err := fs.WalkDir(repo, root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if !d.IsDir() {
				if path.Ext(p) == ".go" {
					return fn(p)
				}
				return nil
			}
			if n := d.Name(); n == "testdata" || strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_") {
				return fs.SkipDir
			}
			if _, err := fs.Stat(repo, path.Join(p, "go.mod")); err == nil {
				return fs.SkipDir
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// imports are the imports of the Go file at p that are not of the standard
// library.
func imports(repo fs.FS, p string) ([]edge, error) {
	src, err := fs.ReadFile(repo, p)
	if err != nil {
		return nil, err
	}
	f, err := parser.ParseFile(token.NewFileSet(), p, src, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	from := relative(path.Dir(p))
	if p == workerCommand {
		from = p
	}
	var out []edge
	for _, spec := range f.Imports {
		to, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			return nil, err
		}
		if own, ok := strings.CutPrefix(to, modulePath+"/"); ok {
			to = relative(own)
		} else if !external(to) {
			continue
		}
		out = append(out, edge{from: from, to: to, test: strings.HasSuffix(p, "_test.go")})
	}
	return out, nil
}

// importProblems judges every import below the roots in repo, and reports each
// exception none of them uses.
func importProblems(repo fs.FS, roots []string, exceptions []exception) []string {
	used := make([]bool, len(exceptions))
	var out []string
	err := walkGo(repo, roots, func(p string) error {
		edges, err := imports(repo, p)
		if err != nil {
			out = append(out, err.Error())
		}
		for _, e := range edges {
			for i, x := range exceptions {
				used[i] = used[i] || x.from == e.from && x.to == e.to
			}
			if r, ok := judge(e); !ok {
				out = append(out, fmt.Sprintf("%s imports %s: %s (%s)", p, e.to, r.text, r.name))
			}
		}
		return nil
	})
	if err != nil {
		out = append(out, err.Error())
	}
	for i, x := range exceptions {
		if !used[i] {
			out = append(out, fmt.Sprintf("%s no longer imports %s; remove its exception", x.from, x.to))
		}
		if x.reason == "" {
			out = append(out, fmt.Sprintf("the exception for %s importing %s gives no reason", x.from, x.to))
		}
	}
	slices.Sort(out)
	return out
}

func TestUnitImports(t *testing.T) {
	for _, p := range importProblems(repofiles.FS(t, "."), goRoots, exceptions) {
		t.Error(p)
	}
}

// TestUnitImportRules holds each rule to an import it allows and one it
// refuses, and to deciding both itself.
func TestUnitImportRules(t *testing.T) {
	const code, test = false, true
	cases := map[string]struct{ allow, refuse []edge }{
		"own-package": {allow: []edge{{"runs/core/trigger", "runs/core/trigger", test}, {"runs", "runs", test}}},
		"graph-sdk": {
			allow:  []edge{{"test/lab/chatlive/msgraph", graphSDK, code}},
			refuse: []edge{{"test/lab/chatlive", graphSDK, code}, {"events/adapters/teams", graphSDK + "-core", code}},
		},
		"no-database": {refuse: []edge{
			{"iac/plan", pgx + "/v5", code}, {"agent/launcher", pgx + "/v5", code}, {workerCommand, pgx + "/v5", code},
		}},
		"api": {
			allow: []edge{
				{"stacks/api", "kernel", code},
				{"stacks/api", "kernel/search", code},
				{"stacks/api", "platform/outbox", code},
				{"stacks/api", "platform/testkit/repofiles", test},
			},
			refuse: []edge{
				{"stacks/api", "platform/outboxutil", code},
				{"stacks/api", "platform/tx", code},
				{"stacks/api", "iac/version", code},
				{"stacks/api", "access/api", code},
				{"stacks/api", "stacks/core/stack", code},
				{"stacks/api", "github.com/go-chi/chi/v5", code},
				{"stacks/api", "platform/testkit/repofiles", code},
			},
		},
		"other-modules": {allow: []edge{{"stacks/adapters/postgres", pgx + "/v5", code}, {"pkg/sdk", "github.com/go-chi/chi/v5", code}}},
		"layout": {
			allow:  []edge{{"app", "layout", test}},
			refuse: []edge{{"app", "layout", code}, {"stacks", "layout", test}},
		},
		"devtools": {
			allow: []edge{{"tools/specref", "devtools/specref", code}, {"devtools/lab", "devtools/lab/tunnel", code}, {"api", "devtools/specref", test}},
			refuse: []edge{
				{"stacks/core/stack", "devtools/specref", code},
				{"test/acceptance/internal/steps/api", "devtools/specref", code},
				{"platform/queue", "devtools/specref", code},
				{"app", "devtools/specref", test},
				{"api", "devtools/specref", code},
			},
		},
		"acceptance": {
			allow: []edge{
				{"test/acceptance", "test/acceptance/internal/steps/auth", test},
				{"test/acceptance/internal/steps/api", "test/acceptance/internal/harness", code},
			},
			refuse: []edge{
				{"test/acceptance/internal/harness", "test/acceptance/internal/steps/auth", code},
				{"test/acceptance/internal/steps/api", "test/acceptance/internal/steps/auth", code},
				{"test/deps", "test/acceptance", code},
				{"devtools/lab", "test/acceptance", code},
				{"test/lab/capabilityprofile", "test/acceptance", code},
				{"test/specref", "test/acceptance", code},
				{"platform/testkit/repofiles", "test/acceptance", code},
			},
		},
		"repofiles": {refuse: []edge{{"platform/testkit/repofiles", "kernel", code}, {"platform/testkit/repofiles", "test/deps", test}}},
		"test-specs": {
			allow:  []edge{{"test/specref", "platform/testkit/repofiles", test}},
			refuse: []edge{{"test/specref", "kernel", code}, {"test/openapibundle", "platform/testkit/repofiles", code}},
		},
		"test-deps": {refuse: []edge{{"test/deps", "test/lab/capabilityprofile", code}}},
		"lab-tests": {
			allow: []edge{
				{"test/lab/githubapp", "platform/private", code},
				{"test/lab/vcslive", "platform/private", code},
				{"test/lab/vcslive", "platform/testkit/repofiles", code},
			},
			refuse: []edge{
				{"test/lab/capabilityprofile", "kernel", code},
				{"test/lab/githubapp", "kernel", code},
				{"test/lab/vcslive", "kernel", code},
				{"test/lab/deployment", "platform/private", code},
			},
		},
		"lab": {
			allow:  []edge{{"devtools/lab/tunnel", "test/lab/vcslive", code}, {"devtools/lab/chat", "test/slackapi", test}},
			refuse: []edge{{"devtools/lab", "test/planfixtures", code}},
		},
		"test-support": {
			allow: []edge{
				{"stacks/adapters/postgres", "test/deps", test},
				{"platform/sql/sqltest", "test/deps", code},
				{"vendors/adapters/index/indextest", "platform/testkit/repofiles", code},
				{"tools/planfixtures", "test/planfixtures", code},
			},
			refuse: []edge{{"stacks/core/stack", "test/deps", code}, {"app", "platform/testkit/repofiles", code}},
		},
		"public": {
			allow:  []edge{{"pkg/sdk", "pkg/client/api", code}},
			refuse: []edge{{"pkg/sdk", "kernel", code}},
		},
		"iac": {
			allow:  []edge{{"iac/plan", "iac/version", code}, {"iac/plan", "kernel", code}},
			refuse: []edge{{"iac/plan", "platform/sql", code}, {"iac/plan", "stacks/api", code}, {"iac/plan", "pkg/sdk", code}},
		},
		"agent": {
			allow: []edge{
				{"agent/launcher", "iac/workflow", code},
				{"agent/launcher", "platform/seal", code},
				{workerCommand, "agent/cli", code},
				{"agent/cloudauth", "cloud/adapters/aws/awsfake", test},
			},
			refuse: []edge{
				{"agent/launcher", "platform/sql", code},
				{"agent/launcher", "pkg/sdk", code},
				{"agent/launcher", "workers/api", code},
				{"agent/cloudauth", "cloud/adapters/aws/awsfake", code},
				{"agent/launcher", "cloud/adapters/aws/awsfake", test},
				{"agent/cloudauth", "platform/sql", test},
				{workerCommand, "app", code},
			},
		},
		"ctl": {
			allow:  []edge{{"ctl", "pkg/sdk", code}, {"cmd/infraweavectl", "ctl", code}, {"ctl", "platform/buildinfo", code}},
			refuse: []edge{{"ctl", "kernel", code}, {"ctl", "pkg/client/api", code}, {"cmd/infraweavectl", "app", code}},
		},
		"kernel": {
			allow:  []edge{{"kernel/search", "kernel", code}},
			refuse: []edge{{"kernel", "platform/tx", code}, {"kernel", "stacks/api", code}},
		},
		"platform": {
			allow: []edge{{"platform/rego", "iac/sanitize", code}, {"platform/httpkit/problem", "pkg/sdk", test}},
			refuse: []edge{
				{"platform/queue", "stacks/api", code},
				{"platform/queue", "app", code},
				{"platform/queue", "gateway/expressions", code},
				{"platform/queue", "agent/wire", code},
			},
		},
		"gateway": {
			allow:  []edge{{"gateway/expressions", "platform/expr", code}},
			refuse: []edge{{"gateway/expressions", "stacks/api", code}, {"gateway/expressions", "app", code}},
		},
		"constructor": {
			allow: []edge{
				{"app", "stacks", code},
				{"app/config", "runs", code},
				{"cmd/infraweave", "stacks", code},
				{"runs/runstest", "runs", code},
				{"devtools/lab/password", "access", test},
			},
			refuse: []edge{
				{"stacks/core/stack", "runs", code},
				{"stacks/core/stack", "stacks", test},
				{"runs/runstest", "stacks", code},
				{"test/acceptance/internal/steps/runs", "runs", code},
				{"devtools/lab/password", "access", code},
			},
		},
		"core": {refuse: []edge{{"runs/core/trigger", "runs/adapters/postgres", code}, {"runs/core/trigger", "runs/adapters/postgres", test}}},
		"own-domain": {allow: []edge{
			{"runs/adapters/http", "runs/core/trigger", code}, {"runs/core/trigger", "platform/tx", code}, {"runs/core/trigger", "kernel", code},
		}},
		"declared-graph": {
			allow: []edge{{"runs/core/trigger", "stacks/api", code}},
			refuse: []edge{
				// What the compiler refused while a domain's packages lay
				// under an internal directory of its own.
				{"stacks/core/stack", "workers/core/worker", code},
				{"stacks/adapters/postgres", "workers/adapters/postgres", code},
				{"vcs/core/push", "runs/runstest", test},
				{"features/core/entitlement", "access/api", code},
				{"access/core/user", "stacks/api", code},
				{"workers/core/worker", "stacks/api", code},
				{"vendors/core/catalogue", "stacks/api", code},
				{"stacks/core/stack", "runs/api", code},
				{"configuration/core/contexts", "runs/api", code},
				{"policies/core/policy", "runs/api", code},
				{"cloud/core/integration", "runs/api", code},
				{"runs/core/trigger", "vcs/api", code},
				{"state/core/version", "vcs/api", code},
				{"registry/core/module", "vcs/api", code},
				{"vcs/core/push", "events/api", code},
				{"schedules/core/schedule", "vcs/api", code},
				{"events/core/webhooks", "configuration/api", code},
			},
		},
		"domain": {
			allow: []edge{{"stacks/core/stack", "iac/version", code}},
			refuse: []edge{
				{"policies/core/policy", "iac/version", code},
				{"stacks/core/stack", "app/config", code},
				{"stacks/core/stack", "gateway/expressions", code},
				{"stacks/core/stack", "agent/wire", code},
				{"stacks/core/stack", "pkg/sdk", code},
				{"stacks/core/stack", "api", test},
			},
		},
		"domain-internals": {
			allow: []edge{
				{"app", "vcs/adapters/github/githubfake", test},
				{"test/acceptance/internal/steps/runs", "policies/policiestest", code},
				{"devtools/lab/app", "vcs/vcstest/labrepo", code},
				{"devtools/dataview", "features/core/catalogue", test},
			},
			refuse: []edge{
				{"app", "runs/core/trigger", code},
				{"app", "runs/core/trigger", test},
				{"app", "vcs/adapters/github/githubfake", code},
				{"cmd/infraweave", "runs/adapters/postgres", code},
				{"test/acceptance/internal/steps/runs", "runs/core/trigger", code},
				{"devtools/dataview", "features/core/catalogue", code},
			},
		},
		"app": {
			allow:  []edge{{"cmd/infraweave", "app", code}, {"devtools/lab/password", "app", code}},
			refuse: []edge{{"test/acceptance/internal/harness", "app", code}, {"devtools/dataview", "app", code}},
		},
	}
	for _, r := range rules {
		c, ok := cases[r.name]
		if !ok {
			t.Errorf("rule %s has no case", r.name)
		}
		delete(cases, r.name)
		for want, edges := range map[bool][]edge{true: c.allow, false: c.refuse} {
			for _, e := range edges {
				got, ok := judge(e)
				if got == nil || got.name != r.name || ok != want {
					by := "no rule"
					if got != nil {
						by = got.name
					}
					t.Errorf("%+v: allowed %t by %s; want %t by %s", e, ok, by, want, r.name)
				}
			}
		}
	}
	for name := range cases {
		t.Errorf("cases for %s, which is no rule", name)
	}
}

func goFile(paths ...string) *fstest.MapFile {
	var b strings.Builder
	b.WriteString("package x\n\nimport (\n")
	for _, p := range paths {
		b.WriteString("\t_ " + strconv.Quote(p) + "\n")
	}
	b.WriteString(")\n")
	return &fstest.MapFile{Data: []byte(b.String())}
}

func TestUnitImportWalk(t *testing.T) {
	const m = modulePath + "/internal/"
	barred := goFile(m + "app")
	repo := fstest.MapFS{
		"internal/runs/core/trigger/trigger.go":      goFile("fmt", "example.com/x", m+"stacks/api", m+"runs/adapters/postgres"),
		"internal/runs/core/trigger/trigger_test.go": goFile(m + "runs/core/trigger"),
		"internal/kernel/testdata/x.go":              barred,
		"internal/kernel/.cache/x.go":                barred,
		"internal/kernel/_old/x.go":                  barred,
		"internal/kernel/nested/go.mod":              {Data: []byte("module example.com/nested\n")},
		"internal/kernel/nested/x.go":                barred,
		"internal/kernel/notes.md":                   {},
		"internal/vcs/broken.go":                     {Data: []byte("packag vcs\n")},
		"cmd/infraweave/agent.go":                    goFile(m+"app", m+"agent/cli"),
		"cmd/infraweave/main.go":                     goFile(m + "app"),
	}
	got := importProblems(repo, []string{"internal", "cmd", "tools"}, []exception{{"a", "b", ""}})
	want := []string{
		"a no longer imports b; remove its exception",
		"cmd/infraweave/agent.go imports app: ",
		"internal/runs/core/trigger/trigger.go imports runs/adapters/postgres: ",
		"internal/vcs/broken.go:1:1: expected 'package'",
		"the exception for a importing b gives no reason",
		"tools: ",
	}
	if len(got) != len(want) {
		t.Fatalf("got %d problems, want %d:\n%s", len(got), len(want), strings.Join(got, "\n"))
	}
	for i := range want {
		if !strings.HasPrefix(got[i], want[i]) {
			t.Errorf("problem %d = %q, want prefix %q", i, got[i], want[i])
		}
	}
}
