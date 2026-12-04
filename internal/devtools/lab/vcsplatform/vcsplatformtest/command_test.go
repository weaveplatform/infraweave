package vcsplatformtest

import (
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
)

func TestUnitFixtureProcessHasAlreadyEndedWhenReturned(t *testing.T) {
	p, err := Runner(func(command.Spec) error { return nil }).Start(command.Spec{})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-p.Done():
	default:
		t.Error("the completed fixture did not signal its exit")
	}
	if err := errors.Join(p.Wait(), p.Terminate(time.Second, time.Second)); err != nil {
		t.Fatal(err)
	}
}

func TestUnitTLSFixtureRefusesAMissingCertificate(t *testing.T) {
	_, start := TLS(t, http.NewServeMux())
	if err := start(filepath.Join(t.TempDir(), "missing-cert"), "missing-key"); err == nil {
		t.Fatal("TLS started without its fixture certificate")
	}
}
