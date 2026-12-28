package calling

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	eventsapi "github.com/weaveplatform/infraweave/internal/events/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	policyapi "github.com/weaveplatform/infraweave/internal/policies/api"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// The default payloads. Times are Unix seconds.
//
// ref: decision 0015 § "Default payloads"
type (
	runPayload struct {
		Account      string          `json:"account"`
		State        kernel.RunState `json:"state"`
		StateVersion int64           `json:"stateVersion"`
		Timestamp    int64           `json:"timestamp"`
		Run          runDocument     `json:"run"`
		Stack        stackDocument   `json:"stack"`
	}
	runDocument struct {
		ID          kernel.ULID    `json:"id"`
		Branch      string         `json:"branch"`
		Commit      commitDocument `json:"commit"`
		CreatedAt   int64          `json:"createdAt"`
		Delta       *deltaDocument `json:"delta"`
		TriggeredBy *string        `json:"triggeredBy"`
		Type        kernel.RunType `json:"type"`
	}
	commitDocument struct {
		AuthorLogin *string `json:"authorLogin"`
		AuthorName  string  `json:"authorName"`
		Hash        string  `json:"hash"`
		Message     string  `json:"message"`
		Timestamp   int64   `json:"timestamp"`
		URL         string  `json:"url"`
	}
	deltaDocument struct {
		Added     int `json:"added"`
		Changed   int `json:"changed"`
		Deleted   int `json:"deleted"`
		Resources int `json:"resources"`
	}
	stackDocument struct {
		ID          string   `json:"id"`
		Name        string   `json:"name"`
		Description string   `json:"description"`
		Labels      []string `json:"labels"`
	}
	errorPayload struct {
		Title    string `json:"title"`
		Body     string `json:"body"`
		Error    string `json:"error"`
		Severity string `json:"severity"`
		Account  string `json:"account"`
	}
	versionPayload struct {
		Account   string          `json:"account"`
		Timestamp int64           `json:"timestamp"`
		Module    moduleDocument  `json:"module"`
		Version   versionDocument `json:"version"`
	}
	moduleDocument struct {
		ID                string `json:"id"`
		Name              string `json:"name"`
		TerraformProvider string `json:"terraformProvider"`
		Space             string `json:"space"`
	}
	// versionDocument is of a version that was just released, so Yanked is
	// always false.
	versionDocument struct {
		ID     string `json:"id"`
		Number string `json:"number"`
		State  string `json:"state"`
		Yanked bool   `json:"yanked"`
	}
)

// body is what the request carries: rule's payload, or the default of m's
// kind.
func (s *Service) body(ctx context.Context, account kernel.AccountID, m port.Message, rule policyapi.WebhookMessage) ([]byte, error) {
	body := []byte(rule.Payload)
	if len(body) == 0 || bytes.Equal(body, []byte("null")) {
		document, err := s.payload(ctx, account, m)
		if err != nil {
			return nil, err
		}
		var buffer bytes.Buffer
		encoder := json.NewEncoder(&buffer)
		encoder.SetEscapeHTML(false)
		if err := encoder.Encode(document); err != nil {
			return nil, unsent("encode the default payload: %s", err)
		}
		body = bytes.TrimSuffix(buffer.Bytes(), []byte("\n"))
	}
	if int64(len(body)) > s.d.MaxBody {
		return nil, unsent("the body of %d bytes is over the limit of %d", len(body), s.d.MaxBody)
	}
	return body, nil
}

func (s *Service) payload(ctx context.Context, account kernel.AccountID, m port.Message) (any, error) {
	if m.Event.Kind == eventsapi.WorkerUsageKind {
		return m.Event.Document, nil
	}
	name, err := s.d.Accounts.Slug(ctx, account)
	if err != nil {
		return nil, fmt.Errorf("name the account: %w", err)
	}
	switch m.Event.Kind {
	case runsapi.UpdatedKind:
		return s.runPayload(ctx, account, name, m)
	case internalerror.Kind:
		return internalPayload(name, m)
	case registryapi.VersionUpdatedKind:
		var doc registryapi.VersionUpdated
		if err := json.Unmarshal(m.Event.Document, &doc); err != nil {
			return nil, unsent("decode the module version: %s", err)
		}
		return versionPayload{
			Account: name, Timestamp: m.Event.OccurredAt.Unix(),
			Module:  moduleDocument{ID: doc.Module.ID, Name: doc.Module.Name, TerraformProvider: doc.Module.TerraformProvider, Space: doc.Module.Space.ID},
			Version: versionDocument{ID: doc.Version.ID, Number: doc.Version.Number, State: doc.Version.State},
		}, nil
	default:
		return nil, unsent("the event %s has no default payload", m.Event.Kind)
	}
}

func internalPayload(account string, m port.Message) (any, error) {
	var in struct {
		InternalError struct {
			Error    string `json:"error"`
			Message  string `json:"message"`
			Severity string `json:"severity"`
		} `json:"internal_error"` //nolint:tagliatelle // the policy input's name
	}
	if err := json.Unmarshal(m.Input, &in); err != nil {
		return nil, unsent("decode the internal error: %s", err)
	}
	e := in.InternalError
	return errorPayload{Title: e.Error, Body: e.Message, Error: e.Error, Severity: e.Severity, Account: account}, nil
}

func (s *Service) runPayload(ctx context.Context, account kernel.AccountID, name string, m port.Message) (any, error) {
	var doc runsapi.Updated
	var in struct {
		RunUpdated struct {
			Stack struct {
				Labels []string `json:"labels"`
			} `json:"stack"`
		} `json:"run_updated"` //nolint:tagliatelle // the policy input's name
	}
	if err := errors.Join(json.Unmarshal(m.Event.Document, &doc), json.Unmarshal(m.Input, &in)); err != nil {
		return nil, unsent("decode the run's change of state: %s", err)
	}
	run, err := s.d.Runs.Run(ctx, account, doc.Run.ID)
	if err != nil && !errors.Is(err, runsapi.ErrCheckRunNotFound) {
		return nil, fmt.Errorf("read the event's run: %w", err)
	}
	description, err := s.description(ctx, account, doc)
	if err != nil {
		return nil, err
	}
	commit := doc.Run.Commit
	out := runPayload{
		Account: name, State: doc.State, StateVersion: m.Event.Sequence, Timestamp: seconds(doc.Run.UpdatedAt),
		Run: runDocument{
			ID: doc.Run.ID, Branch: run.Branch, CreatedAt: seconds(doc.Run.CreatedAt), TriggeredBy: doc.Run.TriggeredBy, Type: doc.Run.Type,
			Commit: commitDocument{
				AuthorLogin: run.AuthorLogin, AuthorName: commit.Author, Hash: commit.Hash, Message: commit.Message,
				Timestamp: seconds(commit.CreatedAt), URL: commit.URL,
			},
		},
		Stack: stackDocument{ID: doc.Stack.ID, Name: doc.Stack.Name, Description: description, Labels: append([]string{}, in.RunUpdated.Stack.Labels...)},
	}
	if d := run.Delta; d != nil {
		out.Run.Delta = &deltaDocument{Added: d.Add, Changed: d.Change, Deleted: d.Delete, Resources: d.Resources}
	}
	return out, nil
}

// description is that of the stack or module the run belongs to, empty when
// it is gone.
func (s *Service) description(ctx context.Context, account kernel.AccountID, doc runsapi.Updated) (string, error) {
	if doc.IsModule {
		module, err := s.d.Modules.Get(ctx, account, doc.Stack.ULID)
		if err != nil && !errors.Is(err, registryapi.ErrNotFound) {
			return "", fmt.Errorf("read the run's module: %w", err)
		}
		return module.Description, nil
	}
	stack, err := s.d.Stacks.Get(ctx, account, doc.Stack.ULID)
	if err != nil && !errors.Is(err, stacksapi.ErrNotFound) {
		return "", fmt.Errorf("read the run's stack: %w", err)
	}
	return stack.Description, nil
}

func seconds(nanoseconds int64) int64 { return time.Unix(0, nanoseconds).Unix() }
