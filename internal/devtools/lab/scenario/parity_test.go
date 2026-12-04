package scenario_test

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/scenario"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// makefile is the Makefile's variables and recipes, enough of make to
// expand the accept targets' commands.
type makefile struct {
	vars    map[string]string
	recipes map[string][]string
}

var assignment = regexp.MustCompile(`^(?:export )?([A-Z][A-Z0-9_]*) *(?:\?=|:=|=) *(.*)$`)

func readMakefile(t *testing.T) makefile {
	t.Helper()
	raw, err := repofiles.Read(t, "Makefile")
	if err != nil {
		t.Fatal(err)
	}
	m := makefile{vars: map[string]string{}, recipes: map[string][]string{}}
	target := ""
	for line := range strings.SplitSeq(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		switch {
		case strings.HasPrefix(line, "\t") && target != "":
			m.recipes[target] = append(m.recipes[target], strings.TrimSpace(line))
		case assignment.MatchString(line):
			v := assignment.FindStringSubmatch(line)
			if _, ok := m.vars[v[1]]; !ok {
				m.vars[v[1]] = v[2]
			}
			target = ""
		default:
			target, _, _ = strings.Cut(line, ":")
			if strings.ContainsAny(target, " \t#$") {
				target = ""
			}
		}
	}
	return m
}

// expand expands s as make does for the $(VAR), $(if c,a,b) and
// $(strip x) it uses, and $$.
func (m makefile) expand(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '$' || i+1 == len(s) {
			b.WriteByte(s[i])
			continue
		}
		if s[i+1] == '$' {
			b.WriteByte('$')
			i++
			continue
		}
		end, depth := i+2, 1
		for ; depth > 0; end++ {
			switch s[end] {
			case '(':
				depth++
			case ')':
				depth--
			}
		}
		b.WriteString(m.call(s[i+2 : end-1]))
		i = end - 1
	}
	return b.String()
}

func (m makefile) call(body string) string {
	if args, ok := strings.CutPrefix(body, "if "); ok {
		parts := splitArgs(args)
		if strings.TrimSpace(m.expand(parts[0])) != "" {
			return m.expand(parts[1])
		}
		if len(parts) > 2 {
			return m.expand(parts[2])
		}
		return ""
	}
	if arg, ok := strings.CutPrefix(body, "strip "); ok {
		return strings.TrimSpace(m.expand(arg))
	}
	return m.expand(m.vars[body])
}

// splitArgs splits a function's arguments at the commas outside
// parentheses.
func splitArgs(s string) []string {
	var out []string
	depth, start := 0, 0
	for i, r := range s {
		switch {
		case r == '(':
			depth++
		case r == ')':
			depth--
		case r == ',' && depth == 0:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

// command is the expanded go test command of target's recipe, split into
// its environment prefix and the arguments after $(GO).
func (m makefile) command(t *testing.T, target string) (env, args []string) {
	t.Helper()
	i := slices.IndexFunc(m.recipes[target], func(l string) bool { return strings.Contains(l, "$(GO) test") })
	if i < 0 {
		t.Fatalf("make %s runs no go test: %v", target, m.recipes[target])
	}
	words := strings.Fields(m.expand(m.recipes[target][i]))
	at := slices.Index(words, "go")
	for j, w := range words {
		words[j] = strings.Trim(w, "'")
	}
	return words[:at], words[at+1:]
}

// slashed are the arguments with slash paths: the Makefile joins
// $(CURDIR) and the coverage directory with a slash on every system.
func slashed(args []string) []string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = filepath.ToSlash(a)
	}
	return out
}

func TestUnitPartitionRunsMakeAcceptsCommand(t *testing.T) {
	m := readMakefile(t)
	for _, name := range []string{"core", "identity", "terraform-plans", "terraform-vcs", "terraform", "run-credentials", "runs", "integrations"} {
		m.vars["GO"], m.vars["MODULE"], m.vars["CURDIR"], m.vars["PARTITION"] = "go", scenario.Module, root, name
		env, args := m.command(t, "accept")
		inv, err := scenario.Build(scenario.Options{Suite: suiteNamed(t, name), Root: root, Directory: directory})
		if err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(slashed(inv.Args), slashed(args)) {
			t.Errorf("%s: the lab runs go %v; make accept runs go %v", name, inv.Args, args)
		}
		for _, kv := range env {
			if !slices.Contains(inv.Env, filepath.FromSlash(kv)) {
				t.Errorf("%s: make accept sets %s; the lab's environment %v", name, kv, inv.Env)
			}
		}
	}
}

func TestUnitNativeRunsMakeAcceptNativesCommand(t *testing.T) {
	m := readMakefile(t)
	m.vars["GO"], m.vars["MODULE"], m.vars["CURDIR"] = "go", scenario.Module, root
	env, args := m.command(t, "accept-native")
	inv, err := scenario.Build(scenario.Options{Suite: suiteNamed(t, "native"), Root: root, Directory: directory})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(slashed(inv.Args), slashed(args)) {
		t.Errorf("the lab runs go %v; make accept-native runs go %v", inv.Args, args)
	}
	if !slices.Equal(env, []string{scenario.EnvPartition + "="}) || !slices.Contains(inv.Env, env[0]) {
		t.Errorf("make accept-native sets %v; the lab's environment %v", env, inv.Env)
	}
}

func TestUnitFIPSAndStressAreTheMakefiles(t *testing.T) {
	m := readMakefile(t)
	if got := m.expand(m.vars["INFRAWEAVE_ACCEPT_STRESS"]); got != scenario.DefaultStress {
		t.Errorf("make accept-stress's default %q; the lab's %q", got, scenario.DefaultStress)
	}
	if got := []string{"GOFIPS140=" + m.vars["GOFIPS140"], "GODEBUG=" + m.vars["GODEBUG"]}; !slices.Equal(got, scenario.FIPSEnv) {
		t.Errorf("make FIPS=1 exports %v; the lab sets %v", got, scenario.FIPSEnv)
	}
	if !slices.Contains(m.recipes["accept-stress"], "INFRAWEAVE_ACCEPT_STRESS='$(INFRAWEAVE_ACCEPT_STRESS)' $(MAKE) accept PARTITION=$(PARTITION)") {
		t.Errorf("make accept-stress no longer hands accept the stress: %v", m.recipes["accept-stress"])
	}
}

var (
	labctlCommand = regexp.MustCompile(`(?s)command = \[("go", "test".*?)\]`)
	labctlEnv     = regexp.MustCompile(`(?s)env = dict\(os\.environ, (GOWORK=.*?)\)\n`)
	labctlKey     = regexp.MustCompile(`([A-Z][A-Z0-9_]+)=`)
	labctlFIPS    = regexp.MustCompile(`env\.update\((GOFIPS140="certified", GODEBUG="fips140=only")\)`)
)

// A features suite on a lab platform runs labctl.py run's go test command
// and variables, through TestE2EFeatures rather than TestAccFeatures.
func TestUnitLabPlatformRunsLabctlsCommand(t *testing.T) {
	raw, err := repofiles.Read(t, "test/terraform/lab/labctl.py")
	if err != nil {
		t.Fatal(err)
	}
	source := strings.ReplaceAll(string(raw), "\r\n", "\n")
	list := labctlCommand.FindStringSubmatch(source)
	if list == nil {
		t.Fatal("labctl.py run builds no go test command")
	}
	var args []string
	for _, w := range strings.Split(list[1], ",") {
		w = strings.TrimSpace(w)
		if strings.HasPrefix(w, `"`) && strings.HasSuffix(w, `"`) {
			args = append(args, strings.Trim(w, `"`))
		}
	}
	inv, err := scenario.Build(scenario.Options{
		Suite: suiteNamed(t, "policies"), Root: root, Directory: directory, Manifest: filepath.Join(directory, scenario.ManifestFile),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := slices.Clone(args[1:])
	want[slices.Index(want, "^TestAccFeatures$")] = "^TestE2EFeatures$"
	got := inv.Args[:len(want)]
	if !slices.Equal(got, want) || inv.Args[len(inv.Args)-1] != "-test.gocoverdir="+filepath.Join(directory, "coverage") {
		t.Errorf("the lab runs go %v; labctl.py go %v with the scenario renamed", inv.Args, want)
	}
	environment := labctlEnv.FindStringSubmatch(source)
	if environment == nil {
		t.Fatal("labctl.py run builds no go test environment")
	}
	keys := labctlKey.FindAllStringSubmatch(environment[1], -1)
	keys = append(keys, []string{"", deployment.EnvLabManifest})
	for _, k := range keys {
		if !slices.ContainsFunc(inv.Env, func(kv string) bool { return strings.HasPrefix(kv, k[1]+"=") }) {
			t.Errorf("labctl.py run sets %s; the lab's environment %v", k[1], inv.Env)
		}
	}
	if !strings.Contains(source, `env.pop("INFRAWEAVE_ACCEPT_BINARY", None)`) || slices.ContainsFunc(inv.Env, func(kv string) bool {
		return strings.HasPrefix(kv, scenario.EnvBinary+"=")
	}) {
		t.Error("labctl.py run drops INFRAWEAVE_ACCEPT_BINARY, and so must the lab")
	}
	if fips := labctlFIPS.FindStringSubmatch(source); fips == nil ||
		strings.ReplaceAll(fips[1], `"`, "") != strings.Join(scenario.FIPSEnv, ", ") {
		t.Errorf("labctl.py --fips sets %v; the lab %v", fips, scenario.FIPSEnv)
	}
	if !strings.Contains(source, `MANIFEST = "`+scenario.ManifestFile+`"`) {
		t.Errorf("labctl.py names the manifest otherwise than %s", scenario.ManifestFile)
	}
}
