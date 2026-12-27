package logs_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/weaveplatform/infraweave/internal/kernel"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/logs"
	"github.com/weaveplatform/infraweave/internal/runs/internal/core/report"
)

func (s *store) Phase(_ context.Context, account kernel.AccountID, run kernel.ULID, state kernel.RunState, through int64) (int64, int64, error) {
	if err := s.err("Phase"); err != nil {
		return 0, 0, err
	}
	var version int64
	for v, entered := range s.states {
		if entered == state && v <= through && s.run.Account == account && s.run.ID == run {
			version = max(version, v)
		}
	}
	return version, s.counts[version], nil
}

const budget = 64 << 10

func TestUnitPhaseLogIsCutToItsEnd(t *testing.T) {
	small := make([]string, 150)
	for i := range small {
		small[i] = fmt.Sprintf("%d\n", i)
	}
	for name, tt := range map[string]struct {
		bodies []string
		max    int
		want   runsapi.LogTail
	}{
		"empty":                            {nil, budget, runsapi.LogTail{}},
		"as long as allowed":               {[]string{strings.Repeat("a", budget)}, budget, runsapi.LogTail{Text: strings.Repeat("a", budget)}},
		"one byte over":                    {[]string{"b" + strings.Repeat("a", budget)}, budget, runsapi.LogTail{Text: strings.Repeat("a", budget), Cut: true}},
		"exact, with an older chunk":       {[]string{"older\n", strings.Repeat("a", budget)}, budget, runsapi.LogTail{Text: strings.Repeat("a", budget), Cut: true}},
		"cut inside a character":           {[]string{"😀tail"}, 6, runsapi.LogTail{Text: "tail", Cut: true}},
		"cut before a character":           {[]string{"x😀tail"}, 8, runsapi.LogTail{Text: "😀tail", Cut: true}},
		"across chunks":                    {[]string{"one ", "two ", "three"}, 7, runsapi.LogTail{Text: "o three", Cut: true}},
		"more than a page of chunks":       {small, budget, runsapi.LogTail{Text: strings.Join(small, "")}},
		"escapes":                          {[]string{"\x1b[31mred\x1b[0m \x1b]0;title\x07text\n"}, budget, runsapi.LogTail{Text: "red text\n"}},
		"an escape across chunks":          {[]string{"a\x1b", "[31", "mb"}, budget, runsapi.LogTail{Text: "ab"}},
		"an open command ends at its line": {[]string{"a\x1b]0;open\n", "b\n"}, budget, runsapi.LogTail{Text: "a\nb\n"}},
		"cut to its text, not its escapes": {[]string{"xy", strings.Repeat("\x1b[31m", 100), "z"}, 3, runsapi.LogTail{Text: "xyz"}},
		"cut behind an escape":             {[]string{"older ", "\x1b[31m", "tail"}, 4, runsapi.LogTail{Text: "tail", Cut: true}},
		"cut inside a command":             {[]string{"older\n\x1b]0;a long title", " goes on\x07tail"}, 4, runsapi.LogTail{Text: "tail", Cut: true}},
		"one line longer than is read":     {[]string{strings.Repeat("b", budget), strings.Repeat("a", budget), "end"}, 8, runsapi.LogTail{Text: "aaaaaend", Cut: true}},
		"one line of many chunks":          {[]string{"\x1b[1mone", "two", "three\x1b[0m\n"}, budget, runsapi.LogTail{Text: "onetwothree\n"}},
		"only escapes":                     {[]string{"\x1b[31m", "\x1b[0m"}, 1, runsapi.LogTail{}},
		"masked":                           {[]string{"token=***\n"}, budget, runsapi.LogTail{Text: "token=***\n"}},
	} {
		t.Run(name, func(t *testing.T) {
			s, o := planningFixture(tt.bodies...)
			got, err := logs.NewPhaseReader(s, o).PhaseLog(t.Context(), s.run.Account, s.run.ID, kernel.RunStatePlanning, 6, tt.max)
			if err != nil || got != tt.want {
				t.Errorf("%.100q cut %t of %d bytes, %v, want %.100q cut %t of %d", got.Text, got.Cut, len(got.Text), err, tt.want.Text, tt.want.Cut, len(tt.want.Text))
			}
		})
	}
}

func TestUnitPhaseLogOfTheVisitTheCallerKnows(t *testing.T) {
	s, o := planningFixture("first plan\n")
	s.states[2] = kernel.RunStatePreparing
	s.chunks[2], s.counts[2] = []report.Chunk{{Version: 2, State: kernel.RunStatePreparing, Key: "prepare"}}, 1
	o.put("prepare", "prepared\n")
	s.chunks[7], s.counts[7] = []report.Chunk{{Version: 7, State: kernel.RunStatePlanning, Key: "again"}, {Version: 7, State: kernel.RunStatePlanning, Seq: 2, Lost: true}}, 3
	o.put("again", "second plan\n")
	missing := logs.Missing + "\n"
	r := logs.NewPhaseReader(s, o)
	for _, tt := range []struct {
		phase   kernel.RunState
		through int64
		want    string
	}{
		{kernel.RunStatePlanning, 4, "first plan\n"},
		{kernel.RunStatePlanning, 7, "second plan\n" + missing + missing},
		{kernel.RunStatePreparing, 8, "prepared\n"},
		{kernel.RunStatePlanning, 2, ""},
		{kernel.RunStateApplying, 8, ""},
	} {
		if got, err := r.PhaseLog(t.Context(), s.run.Account, s.run.ID, tt.phase, tt.through, budget); err != nil || got != (runsapi.LogTail{Text: tt.want}) {
			t.Errorf("%s through %d is %+v, %v, want %q", tt.phase, tt.through, got, err, tt.want)
		}
	}
	if got, err := r.PhaseLog(t.Context(), kernel.NewAccountID(), s.run.ID, kernel.RunStatePlanning, 8, budget); err != nil || got.Text != "" {
		t.Errorf("another account reads %+v, %v", got, err)
	}
}

func TestUnitPhaseLogFailures(t *testing.T) {
	s, o := planningFixture("body\n")
	read := func(objects logs.PlanningObjects, maxBytes int) error {
		_, err := logs.NewPhaseReader(s, objects).PhaseLog(t.Context(), s.run.Account, s.run.ID, kernel.RunStatePlanning, 6, maxBytes)
		return err
	}
	for _, maxBytes := range []int{0, runsapi.MaxPlanningLogBytes + 1} {
		if err := read(o, maxBytes); !errors.Is(err, runsapi.ErrPlanningLogInput) {
			t.Errorf("%d bytes: %v", maxBytes, err)
		}
	}
	for _, s.fail = range []string{"Phase", "Chunks"} {
		if err := read(o, budget); !errors.Is(err, errDown) {
			t.Errorf("%s fails with %v", s.fail, err)
		}
	}
	s.fail, o.fail = "", "Open"
	if err := read(o, budget); !errors.Is(err, errDown) {
		t.Errorf("an unreachable log store fails with %v", err)
	}
	closed := 0
	broken := planningOpen{open: func(context.Context) (io.ReadCloser, error) {
		return planningReadCloser{Reader: failingPlanningReader{}, close: func() error { closed++; return nil }}, nil
	}}
	if err := read(broken, budget); !errors.Is(err, errDown) || closed != 1 {
		t.Errorf("a broken read fails with %v, closed %d times", err, closed)
	}
}

func TestUnitPhaseLogDoesNotDependOnItsChunks(t *testing.T) {
	const log = "one\x1b[1;31m red\x1b[0m\n\x1b]0;a title\x07two é\x1b]2;open\nthree \x1b(B😀\n\nend\x1b"
	const plain = "one red\ntwo é\nthree 😀\n\nend"
	for size := 1; size <= len(log); size++ {
		var bodies []string
		for rest := log; rest != ""; {
			n := min(size, len(rest))
			bodies, rest = append(bodies, rest[:n]), rest[n:]
		}
		for limit := 1; limit <= len(plain)+1; limit++ {
			want := plain[max(0, len(plain)-limit):]
			for !utf8.RuneStart(want[0]) {
				want = want[1:]
			}
			s, o := planningFixture(bodies...)
			got, err := logs.NewPhaseReader(s, o).PhaseLog(t.Context(), s.run.Account, s.run.ID, kernel.RunStatePlanning, 6, limit)
			if err != nil || got != (runsapi.LogTail{Text: want, Cut: limit < len(plain)}) {
				t.Fatalf("chunks of %d cut to %d: %q cut %t, %v, want %q", size, limit, got.Text, got.Cut, err, want)
			}
		}
	}
}
