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

var (
	assignment = regexp.MustCompile(`^(?:export )?([A-Z][A-Z0-9_]*) *(?:\?=|:=|=) *(.*)$`)
	// conditional is a make conditional, which keeps the recipe it is in.
	conditional = regexp.MustCompile(`^(?:ifeq|ifneq|ifdef|ifndef|else|endif)\b`)
)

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
		case conditional.MatchString(line):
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

// No Make target runs an acceptance or end-to-end test itself:
// infraweave-lab run is the only entry point to them.
func TestUnitNoMakeTargetRunsAnAcceptanceTestDirectly(t *testing.T) {
	m := readMakefile(t)
	for target, recipe := range m.recipes {
		for _, line := range recipe {
			if strings.Contains(line, "$(GO) test") && (strings.Contains(line, "TestAcc") || strings.Contains(line, "TestE2E")) {
				t.Errorf("make %s runs %q; it runs the acceptance suite through infraweave-lab run", target, line)
			}
		}
	}
	for _, target := range []string{"accept", "accept-native"} {
		if !slices.ContainsFunc(m.recipes[target], func(l string) bool { return strings.Contains(l, "$(LAB) run") }) {
			t.Errorf("make %s does not call infraweave-lab run: %v", target, m.recipes[target])
		}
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
	cloudlabCommand = regexp.MustCompile(`(?s)command = \[("go", "test".*?)\]`)
	cloudlabEnv     = regexp.MustCompile(`(?s)env = dict\(os\.environ, (GOWORK=.*?)\)\n`)
	cloudlabKey     = regexp.MustCompile(`([A-Z][A-Z0-9_]+)=`)
	cloudlabFIPS    = regexp.MustCompile(`env\.update\((GOFIPS140="certified", GODEBUG="fips140=only")\)`)
)

// A managed cloud suite runs the go test command and variables of
// cloudlab.py run, which runs those suites in CI.
func TestUnitLabPlatformRunsCloudlabsCommand(t *testing.T) {
	raw, err := repofiles.Read(t, "test/terraform/lab/cloudlab.py")
	if err != nil {
		t.Fatal(err)
	}
	source := strings.ReplaceAll(string(raw), "\r\n", "\n")
	list := cloudlabCommand.FindStringSubmatch(source)
	if list == nil {
		t.Fatal("cloudlab.py run builds no go test command")
	}
	var args []string
	for _, w := range strings.Split(list[1], ",") {
		w = strings.TrimSpace(w)
		if strings.HasPrefix(w, `"`) && strings.HasSuffix(w, `"`) {
			args = append(args, strings.Trim(w, `"`))
		}
	}
	inv, err := scenario.Build(scenario.Options{
		Suite: suiteNamed(t, "workers-aws"), Root: root, Directory: directory, Manifest: filepath.Join(directory, scenario.ManifestFile),
		Tags: "@aws",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := args[1:]
	got := inv.Args[:len(want)]
	if !slices.Equal(got, want) || inv.Args[len(inv.Args)-1] != "-test.gocoverdir="+filepath.Join(directory, "coverage") {
		t.Errorf("the lab runs go %v; cloudlab.py go %v", inv.Args, want)
	}
	environment := cloudlabEnv.FindStringSubmatch(source)
	if environment == nil {
		t.Fatal("cloudlab.py run builds no go test environment")
	}
	keys := cloudlabKey.FindAllStringSubmatch(environment[1], -1)
	keys = append(keys, []string{"", deployment.EnvManifest})
	for _, k := range keys {
		if !slices.ContainsFunc(inv.Env, func(kv string) bool { return strings.HasPrefix(kv, k[1]+"=") }) {
			t.Errorf("cloudlab.py run sets %s; the lab's environment %v", k[1], inv.Env)
		}
	}
	if !strings.Contains(source, `env.pop("INFRAWEAVE_ACCEPT_BINARY", None)`) || slices.ContainsFunc(inv.Env, func(kv string) bool {
		return strings.HasPrefix(kv, scenario.EnvBinary+"=")
	}) {
		t.Error("cloudlab.py run drops INFRAWEAVE_ACCEPT_BINARY, and so must the lab")
	}
	if fips := cloudlabFIPS.FindStringSubmatch(source); fips == nil ||
		strings.ReplaceAll(fips[1], `"`, "") != strings.Join(scenario.FIPSEnv, ", ") {
		t.Errorf("cloudlab.py --fips sets %v; the lab %v", fips, scenario.FIPSEnv)
	}
	if !strings.Contains(source, `MANIFEST = "`+scenario.ManifestFile+`"`) {
		t.Errorf("cloudlab.py names the manifest otherwise than %s", scenario.ManifestFile)
	}
}
