package managedcloudplatform

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sync"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
)

var (
	// anyGUID and accountNumber find what no configuration
	// names, such as another tenant a cloud's message quotes.
	anyGUID       = regexp.MustCompile(`(?i)\b[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}\b`)
	accountNumber = regexp.MustCompile(`\b[0-9]{12,}\b`)
	// stringLiteral is a string of compact JSON, with the colon that makes it a
	// key.
	stringLiteral = regexp.MustCompile(`"(?:[^"\\]|\\.)*":?`)
)

// publicForms adds to r every form an account identifier has, for what a
// public repository's workflow prints or uploads as the run wrote it.
func publicForms(r *evidence.Redactor) {
	forms(r)
	r.Pattern(anyGUID, "[id]")
	r.Pattern(accountNumber, "[number]")
}

// publicRedactor is the run's evidence redactor with publicForms.
func (p *Platform) publicRedactor(directory string, d *journal.Deployment) *evidence.Redactor {
	r := p.evidenceRedactor(directory, d)
	publicForms(r)
	return r
}

// publicWriter prints to next what is written to it, each line redacted
// once it is complete, since a write may end within an identifier.
type publicWriter struct {
	next     io.Writer
	redactor *evidence.Redactor
	mu       sync.Mutex
	partial  []byte
}

func (w *publicWriter) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.partial = append(w.partial, b...)
	end := bytes.LastIndexByte(w.partial, '\n') + 1
	if end == 0 {
		return len(b), nil
	}
	lines := string(w.partial[:end])
	w.partial = append(w.partial[:0], w.partial[end:]...)
	if _, err := io.WriteString(w.next, w.redactor.Scrub(lines)); err != nil {
		return 0, fmt.Errorf("print: %w", err)
	}
	return len(b), nil
}

// flush prints the line that has no end.
func (w *publicWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, _ = io.WriteString(w.next, w.redactor.Scrub(string(w.partial)))
	w.partial = nil
}

// publicCleanup is c with every string value redacted by r. Its strings are
// redacted rather than its JSON text, whose numbers may be as long as an
// account's, and in place, which keeps each cloud's record in its order.
func publicCleanup(r *evidence.Redactor, c journal.Cleanup) (journal.Cleanup, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return journal.Cleanup{}, fmt.Errorf("cleanup record: %w", err)
	}
	raw = stringLiteral.ReplaceAllFunc(raw, func(literal []byte) []byte {
		var value string
		// Marshal wrote each literal, so only a key fails to decode.
		if json.Unmarshal(literal, &value) != nil {
			return literal
		}
		// A string always encodes.
		public, _ := json.Marshal(r.Scrub(value))
		return public
	})
	var out journal.Cleanup
	if err := json.Unmarshal(raw, &out); err != nil {
		return journal.Cleanup{}, fmt.Errorf("cleanup record: %w", err)
	}
	return out, nil
}
