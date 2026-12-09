package hostedvcsproviders_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/command"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/hostedvcsproviders"
)

// failing is a runner whose every command writes stdout and stderr and
// exits 1.
type failing struct{ stdout, stderr string }

type failed struct{ done chan struct{} }

func (e failed) Done() <-chan struct{}                      { return e.done }
func (failed) Wait() error                                  { return &command.ExitError{Code: 1} }
func (failed) Terminate(time.Duration, time.Duration) error { return nil }

func (f failing) Start(s command.Spec) (command.Process, error) {
	_, _ = s.Stdout.Write([]byte(f.stdout))
	_, _ = s.Stderr.Write([]byte(f.stderr))
	done := make(chan struct{})
	close(done)
	return failed{done}, nil
}

func TestUnitAFailingDockerCommandNamesItselfAndCarriesItsStderrTail(t *testing.T) {
	h := hostedvcsproviders.Host{Docker: "docker", Commands: failing{stderr: strings.Repeat("noise\n", 1000) + "no such file\n"}}
	err := hostedvcsproviders.Docker(t.Context(), h, time.Minute, nil, []string{"LAB_TOKEN=s3cret"},
		"exec", "-e", "LAB_TOKEN", "c", "gitlab-ctl", "restart", "puma")
	if !errors.Is(err, hostedvcsproviders.ErrContainer) || !errors.Is(err, command.ErrExit) {
		t.Fatalf("error %v", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "docker exec -e LAB_TOKEN c gitlab-ctl restart puma") || !strings.HasSuffix(msg, "no such file") {
		t.Errorf("error does not name the command and end with its stderr: %q", msg[:min(len(msg), 200)])
	}
	if strings.Contains(msg, "s3cret") || len(msg) > 3000 {
		t.Errorf("error carries an environment value or more than a tail: %d bytes", len(msg))
	}
}

func TestUnitAFailingDockerCommandKeepsItsStdoutForTheCaller(t *testing.T) {
	h := hostedvcsproviders.Host{Docker: "docker", Commands: failing{stdout: "listed\n", stderr: "denied"}}
	var out bytes.Buffer
	err := hostedvcsproviders.Docker(t.Context(), h, time.Minute, &out, nil, "ps")
	if err == nil || out.String() != "listed\n" || !strings.HasSuffix(err.Error(), "denied") {
		t.Errorf("out %q, error %v", out.String(), err)
	}
}

func TestUnitAFailingDockerCommandWithoutOutputEndsAtTheStatus(t *testing.T) {
	err := hostedvcsproviders.Docker(t.Context(), hostedvcsproviders.Host{Docker: "docker", Commands: failing{}}, time.Minute, nil, nil, "rm", "x")
	if err == nil || !strings.HasSuffix(err.Error(), "exit status 1") {
		t.Errorf("error %v", err)
	}
}
