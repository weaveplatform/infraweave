package chat

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

func TestUnitWithoutATerminalNobodyCanAnswer(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = r.Close(), w.Close() }()
	if op, err := Terminal(r, w); op != nil || !errors.Is(err, ErrNoTerminal) {
		t.Errorf("Terminal = %v, %v", op, err)
	}
}

func TestUnitLinesPastedTogetherAreReadOneByOne(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	if _, err := w.WriteString("  the id \nthe secret\nrest"); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	term := &terminal{in: r, out: &out, show: func() { t.Error("the terminal was restored") }}
	term.hidden = term.line
	term.Say("Hello.")
	id, err := term.Ask(t.Context(), "Client ID")
	if err != nil || id != "the id" {
		t.Errorf("Ask = %q, %v", id, err)
	}
	secret, err := term.Secret(t.Context(), "Client Secret")
	if err != nil || secret != "the secret" {
		t.Errorf("Secret = %q, %v", secret, err)
	}
	_ = w.Close()
	if line, err := term.Ask(t.Context(), "More"); line != "" || !errors.Is(err, io.EOF) {
		t.Errorf("Ask at the end = %q, %v", line, err)
	}
	if strings.Contains(out.String(), "the secret") || !strings.Contains(out.String(), "Hello.") || !strings.Contains(out.String(), "Client Secret (not shown)") {
		t.Errorf("the terminal shows %q", out.String())
	}
}

func TestUnitAnInterruptEndsAQuestionAndRestoresTheTerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = w.Close(), r.Close() }()
	restored := false
	term := &terminal{in: r, out: io.Discard, show: func() { restored = true }}
	term.hidden = term.line
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := term.Secret(ctx, "Client Secret"); !errors.Is(err, context.Canceled) || !restored {
		t.Errorf("Secret = %v, restored %t", err, restored)
	}
}
