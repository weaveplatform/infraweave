package journal_test

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// Mirror receives the journal at once and after every write, without
// Resumed, which only the local copy keeps.
func TestUnitMirrorSendsEveryWriteWithoutResumed(t *testing.T) {
	dir := t.TempDir()
	d := &journal.Deployment{
		Schema: journal.Schema, Owner: owner, HostingEnvironment: "aws", Resumed: true,
		Clouds: map[string]*journal.Cloud{"aws": {}},
	}
	j, err := journal.Create(dir, d)
	if err != nil {
		t.Fatal(err)
	}
	var sent [][]byte
	if err := j.Mirror(func(data []byte) error { sent = append(sent, data); return nil }); err != nil {
		t.Fatal(err)
	}
	if err := j.Stage("aws", "cluster", "applying", nil); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 {
		t.Fatalf("mirrored %d writes, want 2", len(sent))
	}
	for _, data := range sent {
		mirrored, err := journal.Decode(data)
		if err != nil || mirrored.Resumed || mirrored.Owner != owner {
			t.Errorf("mirrored %s: %v", data, err)
		}
	}
	if got, err := journal.Decode(sent[1]); err != nil || got.Clouds["aws"].Stages["cluster"] != "applying" {
		t.Errorf("the last mirror %+v %v lacks the stage", got, err)
	}
	local, err := journal.Read(dir)
	if err != nil || !local.Resumed {
		t.Errorf("the local journal %+v %v lost Resumed", local, err)
	}
	raw, err := repofiles.Read(t, filepath.Join(dir, journal.File))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(raw, sent[1]) || !bytes.Equal(bytes.Replace(raw, []byte(`,
  "resumed": true`), nil, 1), sent[1]) {
		t.Errorf("the mirror is not the local journal without resumed:\n%s\n%s", raw, sent[1])
	}
}

// A mirror that fails fails the write, after the local journal is
// written.
func TestUnitAFailedMirrorFailsTheWrite(t *testing.T) {
	dir := t.TempDir()
	d := &journal.Deployment{Schema: journal.Schema, Owner: owner, HostingEnvironment: "aws", Clouds: map[string]*journal.Cloud{"aws": {}}}
	j, err := journal.Create(dir, d)
	if err != nil {
		t.Fatal(err)
	}
	refused := errors.New("store unreachable")
	if err := j.Mirror(func([]byte) error { return refused }); !errors.Is(err, refused) {
		t.Errorf("Mirror = %v, want the store's error", err)
	}
	if err := j.Stage("aws", "cluster", "applying", nil); !errors.Is(err, refused) {
		t.Errorf("Stage = %v, want the store's error", err)
	}
	local, err := journal.Read(dir)
	if err != nil || local.Clouds["aws"].Stages["cluster"] != "applying" {
		t.Errorf("the local journal %+v %v lacks the write whose mirror failed", local, err)
	}
}

func TestUnitDecodeRefusesWhatReadRefuses(t *testing.T) {
	for name, raw := range map[string]string{
		"not JSON":    "{",
		"unknown key": `{"schema":2,"owner":"` + owner + `","hostingEnvironment":"aws","extra":1}`,
		"schema":      `{"schema":1,"owner":"` + owner + `","hostingEnvironment":"aws"}`,
		"owner":       `{"schema":2,"owner":"someone","hostingEnvironment":"aws"}`,
		"no hosting":  `{"schema":2,"owner":"` + owner + `"}`,
	} {
		if _, err := journal.Decode([]byte(raw)); !errors.Is(err, journal.ErrJournal) && !errors.Is(err, journal.ErrOwner) {
			t.Errorf("%s: Decode = %v", name, err)
		}
	}
	d, err := journal.Decode([]byte(`{"schema":2,"owner":"` + owner + `","hostingEnvironment":"aws"}`))
	if err != nil || d.Owner != owner {
		t.Errorf("Decode = %+v %v", d, err)
	}
}
