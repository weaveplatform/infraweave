package inbox

import (
	"cmp"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	eventsapi "github.com/weaveplatform/infraweave/internal/events/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

var (
	errKind     = errors.New("the inbox does not take this kind of event")
	errSeverity = errors.New("severity must be INFO, WARNING or ERROR")
)

// entry is m as an entry of its account's inbox: what the event concerns
// and says, with the text the policy's rule gives in its place.
func (s *Service) entry(ctx context.Context, m port.Message) (Entry, error) {
	e, code, err := s.describe(ctx, m)
	if err != nil {
		return Entry{}, err
	}
	var rule policyapi.InboxMessage
	if m.Rule != nil {
		if err := json.Unmarshal(m.Rule, &rule); err != nil {
			return Entry{}, permanent("decode the inbox rule", err)
		}
	}
	if rule.Title != nil {
		// An entry without a title can't be told from another in a list.
		e.Title = cmp.Or(*rule.Title, e.Title)
	}
	if rule.Body != nil {
		e.Body = *rule.Body
	}
	if rule.Severity != nil {
		e.Severity = internalerror.Severity(*rule.Severity)
	}
	switch e.Severity {
	case internalerror.Info, internalerror.Warning, internalerror.Error:
	default:
		return Entry{}, permanent(fmt.Sprintf("severity %q", e.Severity), errSeverity)
	}
	e.Title, e.Body = storable(e.Title), storable(e.Body)
	// An error stays in its group whether or not a policy words its entry.
	if m.Policy.IsZero() || m.Target == port.ErrorTarget {
		e.GroupingKey = key(m.Event.Kind, e.Target, code)
	} else {
		e.GroupingKey = key(m.Policy.String(), m.Event.Subject.Kind, m.Event.Subject.ID, e.Title)
	}
	e.Account, e.ID = kernel.AccountID{ULID: m.Account}, kernel.NewULID()
	e.CreatedAt, e.LastOccurrenceAt, e.Occurrences = m.Event.OccurredAt, m.Event.OccurredAt, 1
	return e, nil
}

func key(parts ...string) string { return hex.EncodeToString(digest(parts...)) }

// storable is text without the NUL characters PostgreSQL's text refuses.
func storable(text string) string { return strings.ReplaceAll(text, "\x00", "") }

func permanent(what string, err error) error {
	return queue.Permanent(fmt.Errorf("%s: %w", what, err)) //nolint:wrapcheck // no retry changes the event or its rule
}

// describe is what m's event concerns and says, and the code that tells an
// internal error from another of the same component.
func (s *Service) describe(ctx context.Context, m port.Message) (Entry, string, error) {
	account := kernel.AccountID{ULID: m.Account}
	switch m.Event.Kind {
	case internalerror.Kind:
		var doc internalerror.Document
		if err := json.Unmarshal(m.Event.Document, &doc); err != nil {
			return Entry{}, "", permanent("decode an internal error", err)
		}
		e := Entry{Type: types[doc.Component.Kind], Component: doc.Component.ID, Severity: doc.Severity, Title: doc.Error, Body: doc.Message}
		var err error
		e.Target, err = s.target(ctx, account, doc.Component)
		return e, doc.Code, err
	case runsapi.UpdatedKind:
		e, err := run(m)
		return e, "", err
	case registryapi.VersionUpdatedKind:
		var doc registryapi.VersionUpdated
		if err := json.Unmarshal(m.Event.Document, &doc); err != nil {
			return Entry{}, "", permanent("decode a module version", err)
		}
		return Entry{
			Type: Module, Target: "module/" + doc.Module.ID, Severity: internalerror.Info,
			Title: fmt.Sprintf("Version %s of %s is %s", doc.Version.Number, doc.Module.Name, doc.Version.State),
		}, "", nil
	case eventsapi.WorkerUsageKind:
		var doc eventsapi.WorkerUsage
		if err := json.Unmarshal(m.Event.Document, &doc); err != nil {
			return Entry{}, "", permanent("decode worker usage", err)
		}
		target, err := s.target(ctx, account, internalerror.Component{Kind: internalerror.Account, ID: m.Account})
		return Entry{
			Type: Account, Target: target, Component: m.Account, Severity: internalerror.Severity(doc.Severity),
			Title: "Worker usage is near the limit", Body: doc.Message,
		}, "", err
	}
	return Entry{}, "", permanent(m.Event.Kind, errKind)
}

// run describes a run's change of state, with the link its policy input
// holds as the text.
func run(m port.Message) (Entry, error) {
	var doc runsapi.Updated
	if err := json.Unmarshal(m.Event.Document, &doc); err != nil {
		return Entry{}, permanent("decode a run's change of state", err)
	}
	var input struct {
		Run struct {
			URLs struct {
				Run string `json:"run"`
			} `json:"urls"`
		} `json:"run_updated"` //nolint:tagliatelle // the policy input's name
	}
	if err := json.Unmarshal(m.Input, &input); err != nil {
		return Entry{}, permanent("decode a run's policy input", err)
	}
	e := Entry{
		Type: Stack, Target: "stack/" + doc.Stack.ID, Component: doc.Stack.ULID, Severity: internalerror.Info,
		Title: fmt.Sprintf("A run on %s is %s", doc.Stack.Name, doc.State), Body: input.Run.URLs.Run,
	}
	if doc.IsModule {
		e.Type, e.Target = Module, "module/"+doc.Stack.ID
	}
	return e, nil
}

// types are the entry types of an internal error's components. The API has
// one for an AWS integration alone.
var types = map[string]Type{
	internalerror.Account:          Account,
	internalerror.Stack:            Stack,
	internalerror.Module:           Module,
	internalerror.WorkerPool:       WorkerPool,
	internalerror.AWSIntegration:   AWSIntegration,
	internalerror.AzureIntegration: Account,
	internalerror.VCSIntegration:   Account,
	internalerror.SlackIntegration: Account,
	internalerror.TeamsIntegration: Account,
	internalerror.PolicyComponent:  Policy,
}

// target is c's kind and the ID the API gives it: a stack's, module's or
// account's slug, and the identity of anything else, or of a stack or
// module that is gone.
func (s *Service) target(ctx context.Context, account kernel.AccountID, c internalerror.Component) (string, error) {
	name := c.ID.String()
	switch c.Kind {
	case internalerror.Account:
		slug, err := s.d.Accounts.Slug(ctx, account)
		if err != nil {
			return "", fmt.Errorf("read the account's name: %w", err)
		}
		name = slug
	case internalerror.Stack:
		st, err := s.d.Stacks.Get(ctx, account, c.ID)
		if err != nil && !errors.Is(err, stacksapi.ErrNotFound) {
			return "", err //nolint:wrapcheck // the stacks domain names the read
		}
		name = cmp.Or(st.Slug, name)
	case internalerror.Module:
		module, err := s.d.Modules.Get(ctx, account, c.ID)
		if err != nil && !errors.Is(err, registryapi.ErrNotFound) {
			return "", err //nolint:wrapcheck // the registry names the read
		}
		name = cmp.Or(module.Slug, name)
	}
	return c.Kind + "/" + name, nil
}
