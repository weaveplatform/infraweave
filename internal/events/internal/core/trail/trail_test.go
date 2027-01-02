package trail_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/trail"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

var (
	errDown = errors.New("the database is away")
	now     = time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	account = kernel.NewAccountID()
	living  = kernel.NewULID()
	gone    = kernel.NewULID()
)

type store struct {
	entries []kernel.AuditEntry
	err     error
	pruned  []int64
	before  time.Time
}

func (s *store) SearchTrail(context.Context, kernel.AccountID, search.Input) (search.Result[kernel.AuditEntry], error) {
	out := search.Result[kernel.AuditEntry]{Start: "a", End: "z", HasNext: true, HasPrevious: true}
	for _, e := range s.entries {
		out.Edges = append(out.Edges, search.Edge[kernel.AuditEntry]{Cursor: e.Action, Node: e})
	}
	return out, s.err
}

func (s *store) SuggestTrail(context.Context, kernel.AccountID, search.SuggestionsInput) (search.Suggestions, error) {
	return search.Suggestions{Count: 3}, s.err
}

func (s *store) PruneTrail(_ context.Context, before time.Time, _ int) (int64, error) {
	s.before = before
	if len(s.pruned) == 0 {
		return 0, s.err
	}
	n := s.pruned[0]
	s.pruned = s.pruned[1:]
	return n, nil
}

type accounts struct{ err error }

func (a accounts) Slug(context.Context, kernel.AccountID) (string, error) { return "acme", a.err }

type stacks struct {
	stacksapi.Stacks
	err error
}

func (s stacks) ByIDs(context.Context, kernel.AccountID, []kernel.ULID) (map[kernel.ULID]stacksapi.Stack, error) {
	return map[kernel.ULID]stacksapi.Stack{living: {ID: living, Slug: "infra"}}, s.err
}

func service(s *store) *trail.Service {
	return trail.New(trail.Deps{Store: s, Accounts: accounts{}, Stacks: stacks{}, Retention: 30 * trail.Day, Now: func() time.Time { return now }})
}

func TestUnitSearchNamesTheAccountAndTheRunsStack(t *testing.T) {
	s := &store{entries: []kernel.AuditEntry{
		{Action: "one", Actor: kernel.AuditActor{Stack: living}}, {Action: "two", Actor: kernel.AuditActor{Stack: gone}}, {Action: "three"},
	}}
	got, err := service(s).Search(t.Context(), account, search.Input{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Start != "a" || got.End != "z" || !got.HasNext || !got.HasPrevious || len(got.Edges) != 3 {
		t.Fatalf("page %+v", got)
	}
	for i, want := range []string{"infra", gone.String(), ""} {
		if e := got.Edges[i]; e.Node.RunStack != want || e.Node.Subdomain != "acme" || e.Cursor != s.entries[i].Action {
			t.Errorf("entry %d is %+v, want the stack %q", i, e, want)
		}
	}
	if empty, err := service(&store{}).Search(t.Context(), account, search.Input{}); err != nil || len(empty.Edges) != 0 {
		t.Errorf("an empty trail answers %+v, %v", empty, err)
	}
	if n, err := service(s).Suggest(t.Context(), account, search.SuggestionsInput{}); err != nil || n.Count != 3 {
		t.Errorf("suggested %+v, %v", n, err)
	}
}

func TestUnitSearchFailures(t *testing.T) {
	entries := []kernel.AuditEntry{{Actor: kernel.AuditActor{Stack: living}}}
	for name, d := range map[string]trail.Deps{
		"the store":    {Store: &store{err: errDown}, Accounts: accounts{}, Stacks: stacks{}},
		"the accounts": {Store: &store{entries: entries}, Accounts: accounts{errDown}, Stacks: stacks{}},
		"the stacks":   {Store: &store{entries: entries}, Accounts: accounts{}, Stacks: stacks{err: errDown}},
	} {
		if _, err := trail.New(d).Search(t.Context(), account, search.Input{}); !errors.Is(err, errDown) {
			t.Errorf("without %s: %v", name, err)
		}
	}
}

func TestUnitRetention(t *testing.T) {
	s := &store{pruned: []int64{trail.Batch, trail.Batch, 7}}
	if err := service(s).Prune(t.Context()); err != nil || len(s.pruned) != 0 || !s.before.Equal(now.Add(-30*trail.Day)) {
		t.Errorf("pruned before %s with %v left, %v", s.before, s.pruned, err)
	}
	if err := service(&store{err: errDown}).Prune(t.Context()); !errors.Is(err, errDown) {
		t.Errorf("a failed prune: %v", err)
	}
	if n := service(s).RetentionDays(); n != 30 {
		t.Errorf("%d days", n)
	}
	for _, ok := range []time.Duration{trail.Day, 400 * trail.Day} {
		if err := trail.CheckRetention(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	for _, bad := range []time.Duration{0, -trail.Day, time.Hour, 36 * time.Hour} {
		if err := trail.CheckRetention(bad); !errors.Is(err, trail.ErrRetention) {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

func resource(typ, id, metadata string) kernel.AuditResource {
	return kernel.AuditResource{Type: typ, ID: id, Metadata: json.RawMessage(metadata)}
}

func TestUnitMetadata(t *testing.T) {
	module := resource("MODULE", "U2", `{"id":"terraform-aws-vpc"}`)
	stack := resource("STACK", "U1", `{"id":"infra","name":"Infra"}`)
	for name, c := range map[string]struct {
		of    kernel.AuditResource
		other *kernel.AuditResource
		want  map[string]string
	}{
		"a stack":                       {stack, nil, map[string]string{"kind": "AuditTrailStackMetadata", "id": "infra", "name": "Infra"}},
		"a resource without a name":     {resource("CONTEXT", "U", `{}`), nil, map[string]string{"kind": "AuditTrailContextMetadata", "id": "U", "name": ""}},
		"the account":                   {resource("ACCOUNT", "U", ""), nil, map[string]string{"kind": "AuditTrailAccountMetadata", "subdomain": "acme"}},
		"a role":                        {resource("ROLE", "U", `{"id":"deployer","name":"Deployer"}`), nil, map[string]string{"kind": "AuditTrailRoleMetadata", "id": "deployer", "name": "Deployer", "slug": "deployer"}},
		"a stack's run":                 {resource("RUN", "R", ""), &stack, map[string]string{"kind": "AuditTrailRunMetadata", "id": "R", "stackId": "infra"}},
		"a module's run":                {resource("RUN", "R", ""), &module, map[string]string{"kind": "AuditTrailRunMetadata", "id": "R", "stackId": "terraform-aws-vpc"}},
		"a version":                     {resource("VERSION", "V", ""), &module, map[string]string{"kind": "AuditTrailVersionMetadata", "id": "V", "moduleId": "terraform-aws-vpc"}},
		"a provider":                    {resource("TERRAFORM_PROVIDER", "acme", ""), nil, map[string]string{"kind": "AuditTrailTerraformProviderMetadata", "type": "acme"}},
		"a user":                        {resource("USER", "alice", ""), nil, map[string]string{"kind": "AuditTrailUserMetadata", "username": "alice"}},
		"a stack's webhook":             {resource("WEBHOOK", "W", `{"stackId":"infra"}`), nil, map[string]string{"kind": "AuditTrailWebhookMetadata", "id": "W", "stackId": "infra"}},
		"metadata that isn't an object": {resource("SESSION", "S", `[1]`), nil, map[string]string{"kind": "AuditTrailSessionMetadata", "id": "S"}},
	} {
		got := map[string]string{}
		if err := json.Unmarshal(trail.Metadata(c.of, c.other, "acme"), &got); err != nil || !maps.Equal(got, c.want) {
			t.Errorf("%s is %v, want %v, %v", name, got, c.want, err)
		}
	}
	if got := trail.Metadata(resource("NOTIFICATION", "N", ""), nil, "acme"); got != nil {
		t.Errorf("a notification has the metadata %s", got)
	}
}
