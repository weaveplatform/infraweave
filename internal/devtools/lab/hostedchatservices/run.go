package hostedchatservices

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/acceptancerun"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/capabilityprofile"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// Tag is the tag of the gherkin feature scenarios that reach service.
func Tag(service string) string { return "@chat-service:" + service }

// RunSuite runs the gherkin feature scenarios of the provisioner's service:
// the channel is emptied of the app's messages, the relay starts beside the
// Docker services, the scenarios run, and on every exit the relay stops, the
// app's messages are deleted and the services removed. Neither the commands
// it starts nor what it publishes hold the service's settings. It writes
// result.json into the run directory, which must exist.
func (p *Provisioner) RunSuite(ctx context.Context, l acceptancerun.Lab, o acceptancerun.Options) (journal.Result, error) {
	narrowed := o.Narrowed()
	if p.Out == nil {
		p.Out = l.Out
	}
	tag := Tag(p.Service)
	if o.Tags != "" {
		tag = "(" + tag + ") and (" + o.Tags + ")"
	}
	o.Tags, o.Platform, o.Environ = tag, capabilityprofile.InfrastructureHostedChatServices, p.withoutSettings(o.Environ)
	if l.Out != nil {
		out := &lines{to: l.Out, change: p.published}
		defer out.flush()
		l.Out = out
	}
	result, err := l.Run(ctx, p.leg(), o)
	result.ChatService, result.Narrowed = p.Service, narrowed
	result.Error, result.CleanupError = p.redact(result.Error), p.redact(result.CleanupError)
	p.mu.Lock()
	err = p.redactor.ScrubError(err)
	p.mu.Unlock()
	if werr := errors.Join(journal.WriteJSON(filepath.Join(o.Directory, journal.ResultFile), result), p.scrub(o.Directory)); werr != nil {
		result.Passed = false
		err = errors.Join(err, werr)
	}
	return result, err
}

// lines writes whole lines to to, each changed.
type lines struct {
	to     io.Writer
	change func(string) string
	mu     sync.Mutex
	rest   []byte
}

func (l *lines) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rest = append(l.rest, b...)
	end := bytes.LastIndexByte(l.rest, '\n') + 1
	if end == 0 {
		return len(b), nil
	}
	whole := l.change(string(l.rest[:end]))
	l.rest = append([]byte(nil), l.rest[end:]...)
	if _, err := io.WriteString(l.to, whole); err != nil {
		return 0, fmt.Errorf("%w: %w", ErrPlatform, err)
	}
	return len(b), nil
}

func (l *lines) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = io.WriteString(l.to, l.change(string(l.rest)))
	l.rest = nil
}

// scrub takes what the run keeps to itself out of every file it leaves in
// dir, and what people call the workspace and the member out of its
// evidence, which holds the servers' answers.
func (p *Provisioner) scrub(dir string) error {
	err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || !e.Type().IsRegular() {
			return err
		}
		raw, err := os.ReadFile(path) //nolint:gosec // the run's own file
		if err != nil {
			return err //nolint:wrapcheck // it names the file
		}
		change := p.redact
		if in, err := filepath.Rel(dir, path); err == nil && strings.HasPrefix(filepath.ToSlash(in), evidence.Directory+"/") {
			change = p.published
		}
		if clean := change(string(raw)); clean != string(raw) {
			return evidence.WritePrivate(path, []byte(clean)) //nolint:wrapcheck // as above
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("%w: keep the service's identifiers out of the run's files: %w", ErrPlatform, err)
	}
	return nil
}

// leg is one run against one service: the relay beside the Docker services.
type leg struct {
	p      *Provisioner
	chat   *deployment.Chat
	docker testinfrastructure.Provisioner

	service Service
	target  Target
	relay   *http.Server
}

func (p *Provisioner) leg() *leg {
	chat := &deployment.Chat{Service: p.Service}
	return &leg{p: p, chat: chat, docker: p.Docker(chat)}
}

// Preflight admits the service, asks it about the run's settings, and
// requires what the Docker services need.
func (l *leg) Preflight(ctx context.Context, r testinfrastructure.Run) (testinfrastructure.Prerequisites, error) {
	var none testinfrastructure.Prerequisites
	service, err := l.p.Registry.Lookup(l.p.Service)
	if err != nil {
		return none, err
	}
	h := l.p.host()
	if err := Admit(service, h); err != nil {
		return none, err
	}
	if l.target, err = service.Check(ctx, h); err != nil {
		return none, err //nolint:wrapcheck // the service names itself and the setting
	}
	l.p.keepOut(l.target)
	l.service, l.chat.Channel, l.chat.Member = service, l.target.Channel, l.target.Member
	pre, err := l.docker.Preflight(ctx, r)
	if err != nil {
		return none, fmt.Errorf("the Docker services: %w", err)
	}
	return pre, nil
}

// Up deletes what an earlier run left in the channel, records which service
// the run reaches, starts the relay and then the Docker services. A run that
// fails before the services' journal exists owns nothing, so its relay stops
// here.
func (l *leg) Up(ctx context.Context, r testinfrastructure.Run) (journal.Deployment, error) {
	h := l.p.host()
	n, err := l.service.Clean(ctx, h)
	if err != nil {
		return journal.Deployment{}, fmt.Errorf("delete an earlier run's messages: %w", err)
	}
	if n > 0 {
		line(r, fmt.Sprintf("%s: deleted %d messages an earlier run left", l.p.Service, n))
	}
	if err := journal.WriteJSON(filepath.Join(r.Directory, RecordFile), record{Service: l.p.Service}); err != nil {
		return journal.Deployment{}, fmt.Errorf("the run's record: %w", err)
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp", "127.0.0.1:0")
	if err != nil {
		return journal.Deployment{}, fmt.Errorf("the relay: %w", err)
	}
	l.relay = &http.Server{Handler: l.service.Relay(h, l.target), ReadHeaderTimeout: 10 * time.Second}
	go func(s *http.Server) { _ = s.Serve(listener) }(l.relay)
	l.chat.RelayURL = "http://" + listener.Addr().String()
	j, err := l.docker.Up(ctx, r)
	if err != nil {
		err = fmt.Errorf("the Docker services: %w", err)
		if j.Owner == "" {
			l.stop()
		}
	}
	return j, err
}

func (l *leg) stop() {
	if l.relay != nil {
		_ = l.relay.Close()
	}
}

func (l *leg) Attach(ctx context.Context, r testinfrastructure.Run, j journal.Deployment) (deployment.Manifest, error) {
	return l.docker.Attach(ctx, r, j) //nolint:wrapcheck // the Docker services name what is wrong
}

func (l *leg) Diagnostics(ctx context.Context, r testinfrastructure.Run) error {
	return l.docker.Diagnostics(ctx, r) //nolint:wrapcheck // as above
}

func (l *leg) Down(ctx context.Context, r testinfrastructure.Run) (journal.Cleanup, error) {
	l.stop()
	return l.p.remove(ctx, r, l.service, l.docker)
}

func line(r testinfrastructure.Run, message string) {
	if r.Progress != nil {
		r.Progress.Line("chat", message)
	}
}
