package hostedchatservices

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/journal"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/testinfrastructure"
	"github.com/weaveplatform/infraweave/test/lab/deployment"
)

// RecordFile names the service a run reaches, beside the run's journal, which
// a cleanup in another process reads.
const RecordFile = "chat.json"

type record struct {
	Service string `json:"service"`
}

// Cleanup is what Down did to the service, which cleanup.json records as its
// chat section.
type Cleanup struct {
	Service string `json:"service"`
	// Deleted is how many of the app's messages were still in the channel.
	Deleted int    `json:"deleted"`
	Error   string `json:"error,omitempty"`
}

// Down deletes the app's messages and removes the Docker services of the run
// in r.Directory, in another process than the one that ran it, whose relay
// ended with it. Running it again verifies again that nothing is left.
func (p *Provisioner) Down(ctx context.Context, r testinfrastructure.Run) (journal.Cleanup, error) {
	var rec record
	if err := journal.ReadJSON(filepath.Join(r.Directory, RecordFile), &rec); err != nil {
		return journal.Cleanup{Error: err.Error()}, fmt.Errorf("%w: which service the run reached: %w", ErrPlatform, err)
	}
	p.Service = rec.Service
	service, err := p.Registry.Lookup(rec.Service)
	if err != nil {
		return journal.Cleanup{Error: err.Error()}, err
	}
	h := p.host()
	admitted := Admit(service, h)
	if admitted == nil {
		// The settings alone do not say what the workspace and the app are
		// called, which the files the run left can hold.
		if target, err := service.Check(ctx, h); err == nil {
			p.keepOut(target)
		}
	}
	c, err := p.remove(ctx, r, service, p.Docker(&deployment.Chat{Service: rec.Service}))
	return c, errors.Join(err, p.scrub(r.Directory))
}

// remove deletes the app's messages, removes the Docker services whether or
// not that failed, and adds what became of the messages to cleanup.json.
func (p *Provisioner) remove(ctx context.Context, r testinfrastructure.Run, service Service, docker testinfrastructure.Provisioner) (journal.Cleanup, error) {
	h := p.host()
	chat := Cleanup{Service: service.Spec().Name}
	err := Admit(service, h)
	if err == nil {
		chat.Deleted, err = service.Clean(ctx, h)
	}
	if err != nil {
		chat.Error = p.redact(err.Error())
		err = fmt.Errorf("delete the run's messages from %s: %w", chat.Service, err)
	}
	c, derr := docker.Down(ctx, r)
	raw, merr := json.Marshal(chat)
	c.Chat = raw
	if err = errors.Join(err, derr, merr); err != nil {
		c.Passed = false
		c.Error = p.redact(err.Error())
	}
	if werr := journal.WriteJSON(filepath.Join(r.Directory, journal.CleanupFile), c); werr != nil {
		c.Passed = false
		err = errors.Join(err, fmt.Errorf("cleanup record: %w", werr))
	}
	return c, err
}
