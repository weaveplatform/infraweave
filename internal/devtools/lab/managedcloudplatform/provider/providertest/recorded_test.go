package providertest_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/provider/providertest"
)

// failures records what a Recorded reports instead of failing the test.
type failures struct {
	testing.TB
	reported []string
}

func (f *failures) Errorf(format string, args ...any) {
	f.reported = append(f.reported, fmt.Sprintf(format, args...))
}

func TestUnitRecordedAnswersTheFirstMatchingRule(t *testing.T) {
	tb := &failures{TB: t}
	r := providertest.LoadRecorded(tb, "internal/devtools/lab/managedcloudplatform/provider/providertest/testdata/rules.json")
	run := func(spec command.Spec) (string, string, error) {
		var out, errOut strings.Builder
		spec.Stdout, spec.Stderr = &out, &errOut
		err := command.Run(t.Context(), r, spec)
		return out.String(), errOut.String(), err
	}
	if out, _, err := run(command.Spec{Path: "/usr/bin/cloud", Args: []string{"identity", "show", "--output", "json"}}); err != nil || out != `{"account":"a"}` {
		t.Errorf("identity = %q, %v", out, err)
	}
	var exit *command.ExitError
	if _, stderr, err := run(command.Spec{Path: "cloud", Args: []string{"cluster", "describe"}}); !errors.As(err, &exit) || exit.Code != 1 || stderr != "NotFound" {
		t.Errorf("cluster = %q, %v", stderr, err)
	}
	if out, _, err := run(command.Spec{Path: "kubectl.exe", Args: []string{"apply", "-f", "-"}, Stdin: strings.NewReader("kind: Namespace")}); err != nil || out != "applied" {
		t.Errorf("kubectl = %q, %v", out, err)
	}
	if len(tb.reported) != 0 {
		t.Errorf("reported %v", tb.reported)
	}
	if _, _, err := run(command.Spec{Path: "cloud", Args: []string{"delete", "everything"}}); !errors.As(err, &exit) || exit.Code != 2 {
		t.Errorf("an unmatched command = %v, want exit 2", err)
	}
	if len(tb.reported) != 1 || tb.reported[0] != "unexpected command: cloud delete everything" {
		t.Errorf("reported %v", tb.reported)
	}
	want := []string{"cloud identity show --output json", "cloud cluster describe", "kubectl apply -f -", "cloud delete everything"}
	if got := r.Commands(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("Commands = %q", got)
	}
	if got := r.Stdin(); len(got) != 1 || got[0] != "kind: Namespace" {
		t.Errorf("Stdin = %q", got)
	}
	r.Set(providertest.Rule{CLI: "cloud", Match: []string{"delete"}})
	if _, _, err := run(command.Spec{Path: "cloud", Args: []string{"delete", "everything"}}); err != nil {
		t.Errorf("after Set = %v", err)
	}
	for scene, want := range map[providertest.Scene]string{
		providertest.IdentityMatches: "IdentityMatches", providertest.QuotaKnown: "QuotaKnown", 0: "Scene(0)",
	} {
		if scene.String() != want {
			t.Errorf("%d = %s, want %s", int(scene), scene, want)
		}
	}
}
