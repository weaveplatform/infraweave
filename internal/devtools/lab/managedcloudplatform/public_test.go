package managedcloudplatform

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

const (
	someAccount  = "210987654321"
	someRole     = "arn:aws:iam::" + someAccount + ":role/r"
	someVault    = "/subscriptions/" + someTenant + "/resourceGroups/g"
	identifiable = "assume " + someRole + " of tenant " + someTenant + " in account " + someAccount
)

func holdsIdentifier(text string) bool {
	return strings.Contains(text, someAccount) || strings.Contains(text, someTenant)
}

func TestUnitATestsOutputIsPrintedWithoutIdentifiersLineByLine(t *testing.T) {
	r := &evidence.Redactor{}
	publicForms(r)
	var out bytes.Buffer
	w := &publicWriter{next: &out, redactor: r}
	text := identifiable + "\nok\nthe last line, " + someRole
	for _, b := range []byte(text) {
		if n, err := w.Write([]byte{b}); n != 1 || err != nil {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	if !strings.HasSuffix(out.String(), "\nok\n") {
		t.Errorf("printed %q before the last line ended", out.String())
	}
	w.flush()
	w.flush()
	want := "assume arn:aws:iam::[account_id]:role/r of tenant [id] in account [number]\nok\nthe last line, arn:aws:iam::[account_id]:role/r"
	if out.String() != want {
		t.Errorf("printed %q; want %q", out.String(), want)
	}
}

func TestUnitAPublicWriterReportsWhatItCouldNotPrint(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	_, _ = r.Close(), w.Close()
	if _, err := (&publicWriter{next: w, redactor: &evidence.Redactor{}}).Write([]byte("a line\n")); !errors.Is(err, os.ErrClosed) {
		t.Errorf("Write to a closed file = %v", err)
	}
}

func TestUnitACleanupRecordKeepsItsShapeWithoutIdentifiers(t *testing.T) {
	r := &evidence.Redactor{}
	publicForms(r)
	c := journal.Cleanup{Owner: "iw-lab-1", Passed: true, Error: identifiable, Clouds: map[string]json.RawMessage{
		"aws": json.RawMessage(`{"nanoseconds":123456789012345,"readback":{"inventory":[{"id":"` + someRole + `","owned":true},{"id":"` + someVault + `"}]}}`),
	}}
	got, err := publicCleanup(r, c)
	if err != nil {
		t.Fatal(err)
	}
	if raw := string(got.Clouds["aws"]); holdsIdentifier(raw) || !strings.Contains(raw, `"nanoseconds":123456789012345`) ||
		!strings.Contains(raw, `"id":"arn:aws:iam::[account_id]:role/r"`) || !strings.Contains(raw, `"owned":true`) {
		t.Errorf("aws = %s", raw)
	}
	if holdsIdentifier(got.Error) || got.Owner != c.Owner || !got.Passed {
		t.Errorf("cleanup %+v", got)
	}
	if _, err := publicCleanup(r, journal.Cleanup{Clouds: map[string]json.RawMessage{"aws": json.RawMessage(`{`)}}); err == nil {
		t.Error("a record that is not JSON was cleaned")
	}
}

// The go test's own output, the records a workflow uploads and the error
// the command prints are all public.
func TestUnitAWholeRunPublishesNoAccountIdentifier(t *testing.T) {
	h := newWholeRun(t, map[string]string{first: pass, "second": fail, "third": pass})
	h.profiles.says = identifiable + "\n"
	var out bytes.Buffer
	h.lab.Out = &out
	result, err := h.run(t, first, "second")
	if err == nil {
		t.Fatal("a run with a failed capability profile passed")
	}
	if holdsIdentifier(out.String()) || !strings.Contains(out.String(), "assume arn:aws:iam::[account_id]:role/r") {
		t.Errorf("printed %q", out.String())
	}
	j, jerr := journal.Read(h.inv.run.Directory)
	if jerr != nil {
		t.Fatal(jerr)
	}
	raw, _ := json.Marshal(result)
	published := map[string]string{"the result": string(raw), "the error": err.Error()}
	for _, name := range []string{journal.CleanupFile, journal.ResultFile, ProfilesFile} {
		b, err := repofiles.Read(t, filepath.Join(h.inv.run.Directory, name))
		if err != nil {
			t.Fatal(err)
		}
		published[name] = string(b)
	}
	for cloud, c := range j.Clouds {
		for _, key := range evidence.Redacted {
			for name, text := range published {
				if v := c.Identifiers[key]; v != "" && strings.Contains(text, v) {
					t.Errorf("%s names %s's %s", name, cloud, key)
				}
			}
		}
	}
}
