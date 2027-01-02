package acceptancerun_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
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
// infraweave-lab's run command is the only entry point to them.
func TestUnitNoMakeTargetRunsAnAcceptanceTestDirectly(t *testing.T) {
	m := readMakefile(t)
	for target, recipe := range m.recipes {
		for _, line := range recipe {
			if strings.Contains(line, "$(GO) test") && (strings.Contains(line, "TestAcc") || strings.Contains(line, "TestE2E")) {
				t.Errorf("make %s runs %q; it runs the acceptance tests through infraweave-lab run", target, line)
			}
		}
	}
	for _, target := range []string{"accept", "accept-go-packages"} {
		if !slices.ContainsFunc(m.recipes[target], func(l string) bool { return strings.Contains(l, "$(LAB) run") }) {
			t.Errorf("make %s does not call infraweave-lab run: %v", target, m.recipes[target])
		}
	}
}

func TestUnitFIPSAndStressAreTheMakefiles(t *testing.T) {
	m := readMakefile(t)
	if got := m.expand(m.vars["INFRAWEAVE_ACCEPT_STRESS"]); got != acceptancerun.DefaultStress {
		t.Errorf("make accept-stress's default %q; infraweave-lab's %q", got, acceptancerun.DefaultStress)
	}
	if got := []string{"GOFIPS140=" + m.vars["GOFIPS140"], "GODEBUG=" + m.vars["GODEBUG"]}; !slices.Equal(got, acceptancerun.FIPSEnv) {
		t.Errorf("make FIPS=1 exports %v; infraweave-lab sets %v", got, acceptancerun.FIPSEnv)
	}
	if !slices.Contains(m.recipes["accept-stress"], "INFRAWEAVE_ACCEPT_STRESS='$(INFRAWEAVE_ACCEPT_STRESS)' $(MAKE) accept PARALLEL_JOB_PARTITION=$(PARALLEL_JOB_PARTITION)") {
		t.Errorf("make accept-stress no longer hands accept the stress: %v", m.recipes["accept-stress"])
	}
}
