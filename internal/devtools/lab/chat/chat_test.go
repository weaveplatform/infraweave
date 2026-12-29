package chat

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/chat/workbench"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

// tools are those of a check that never starts anything.
func tools(root string, op Operator) Tools {
	return Tools{
		Environ: func() []string { return nil }, Getenv: none, Now: time.Now, Quick: workbench.Given("https://quick.example.com"), Own: workbench.Given,
		Operator: func() (Operator, error) { return op, nil },
		Checkout: func(context.Context) (string, string, error) { return root, "abc123", nil },
	}
}

func TestUnitSettingsThatCannotBeAreRefused(t *testing.T) {
	for _, s := range []Settings{
		{},
		{Service: "irc"},
		{Service: "slack", PublicURL: "https://chat.example.com"},
		{Service: "slack", Listen: "127.0.0.1:8099"},
		{Service: "slack", PublicURL: "http://chat.example.com", Listen: "127.0.0.1:8099"},
		{Service: "slack", PublicURL: "https://chat.example.com/path", Listen: "127.0.0.1:8099"},
		{Service: "slack", PublicURL: "https://chat.example.com", Listen: "0.0.0.0:8099"},
		{Service: "slack", PublicURL: "https://chat.example.com", Listen: "127.0.0.1:0"},
	} {
		if err := Run(t.Context(), s, tools(t.TempDir(), nil)); !errors.Is(err, ErrSettings) {
			t.Errorf("%+v = %v", s, err)
		}
	}
}

func TestUnitTheOperatorsOwnAddressKeepsItsPort(t *testing.T) {
	address, port, err := tools("", nil).address(Settings{PublicURL: "https://chat.example.com/", Listen: "127.0.0.1:8099"})
	if err != nil || port != "8099" {
		t.Fatalf("port %s, %v", port, err)
	}
	if public, _, err := address(t.Context(), workbench.Local{}); public != "https://chat.example.com" || err != nil {
		t.Errorf("address = %s, %v", public, err)
	}
	if address, port, err := tools("", nil).address(Settings{}); address == nil || port != "" || err != nil {
		t.Errorf("without one = port %q, %v", port, err)
	}
}

// broken builds nothing.
type broken struct{}

func (broken) Start(command.Spec) (command.Process, error) { return nil, errors.ErrUnsupported }

func TestUnitACheckThatCannotStartLeavesNothing(t *testing.T) {
	root, gone := t.TempDir(), errors.New("gone")
	run := func(change func(*Tools, *Settings)) error {
		s, tool := Settings{Service: "slack"}, tools(root, &stage{})
		tool.Commands = broken{}
		change(&tool, &s)
		return Run(t.Context(), s, tool)
	}
	if err := run(func(x *Tools, _ *Settings) {
		x.Operator = func() (Operator, error) { return nil, ErrNoTerminal }
	}); !errors.Is(err, ErrNoTerminal) {
		t.Errorf("without a terminal = %v", err)
	}
	if err := run(func(x *Tools, _ *Settings) {
		x.Checkout = func(context.Context) (string, string, error) { return "", "", gone }
	}); !errors.Is(err, gone) {
		t.Errorf("without a checkout = %v", err)
	}
	file := filepath.Join(root, "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := run(func(_ *Tools, s *Settings) { s.ResultDirectory = file }); err == nil {
		t.Error("a file was taken as the directory")
	}
	// Without Docker the start ends one step earlier.
	if err := run(func(*Tools, *Settings) {}); err == nil || !strings.Contains(err.Error(), "building infraweave") {
		t.Errorf("without a build = %v", err)
	}
	if left, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(DefaultResultDirectory), "*")); err != nil || len(left) > 0 {
		t.Errorf("%v is left, %v", left, err)
	}
}

func TestUnitTheCommandRunsWithItsSettings(t *testing.T) {
	want := errors.New("no settings")
	for _, c := range []struct {
		load error
		want error
	}{{want, want}, {nil, ErrSettings}} {
		cmd := NewCommand(func(*cobra.Command) (Settings, error) { return Settings{}, c.load }, tools("", nil))
		cmd.SetArgs(nil)
		cmd.SetOut(io.Discard)
		cmd.SetErr(io.Discard)
		if err := cmd.ExecuteContext(t.Context()); !errors.Is(err, c.want) {
			t.Errorf("chat = %v, not %v", err, c.want)
		}
	}
}
