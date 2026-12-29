package chat

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"
)

// Operator is the person at the terminal.
type Operator interface {
	// Say tells them something.
	Say(text string)
	// Ask asks for a line.
	Ask(ctx context.Context, question string) (string, error)
	// Secret asks for a line that is not shown.
	Secret(ctx context.Context, question string) (string, error)
}

// ErrNoTerminal is returned where nobody can answer.
var ErrNoTerminal = errors.New("the check needs a person at a terminal: start it by hand, with standard input and output on the terminal")

// terminal is an Operator at a terminal.
type terminal struct {
	in  *os.File
	out io.Writer
	// hidden reads a line that the terminal does not show, and show makes it
	// show lines again after an interrupted one.
	hidden func() ([]byte, error)
	show   func()
}

// Terminal is the person at in and out, both of which must be a terminal.
func Terminal(in, out *os.File) (Operator, error) {
	fd := int(in.Fd())
	if !term.IsTerminal(fd) || !term.IsTerminal(int(out.Fd())) {
		return nil, ErrNoTerminal
	}
	state, err := term.GetState(fd)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrNoTerminal, err)
	}
	return &terminal{
		in: in, out: out,
		hidden: func() ([]byte, error) { return term.ReadPassword(fd) },
		show:   func() { _ = term.Restore(fd, state) },
	}, nil
}

func (t *terminal) Say(text string) { _, _ = fmt.Fprintf(t.out, "\n%s\n", text) }

func (t *terminal) Ask(ctx context.Context, question string) (string, error) {
	_, _ = fmt.Fprintf(t.out, "\n%s\n> ", question)
	return read(ctx, t.line)
}

func (t *terminal) Secret(ctx context.Context, question string) (string, error) {
	_, _ = fmt.Fprintf(t.out, "\n%s (not shown)\n> ", question)
	line, err := read(ctx, t.hidden)
	if ctx.Err() != nil {
		t.show()
	}
	_, _ = fmt.Fprintln(t.out)
	return line, err
}

// line reads up to the end of a line and not a byte further, so that lines
// pasted together are still there for hidden to read.
func (t *terminal) line() ([]byte, error) {
	var out []byte
	one := make([]byte, 1)
	for {
		n, err := t.in.Read(one)
		if n == 1 && one[0] == '\n' {
			return out, nil
		}
		out = append(out, one[:n]...)
		if err != nil {
			return nil, err //nolint:wrapcheck // read names the failure
		}
	}
}

// read answers what from reads, or ends with ctx. A read of a terminal cannot
// be interrupted, so it is left behind, and the command ends soon after.
func read(ctx context.Context, from func() ([]byte, error)) (string, error) {
	type result struct {
		line []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		line, err := from()
		done <- result{line, err}
	}()
	select {
	case <-ctx.Done():
		return "", context.Cause(ctx) //nolint:wrapcheck // the interrupt as it is
	case r := <-done:
		if r.err != nil {
			return "", fmt.Errorf("read the answer: %w", r.err)
		}
		return strings.TrimSpace(string(r.line)), nil
	}
}
