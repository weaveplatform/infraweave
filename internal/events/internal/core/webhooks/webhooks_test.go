package webhooks_test

import (
	"context"
	"crypto/fips140"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
)

var (
	errDown = errors.New("the database is away")
	then    = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	caller  = kernel.Principal{AccountID: kernel.NewAccountID(), ActorID: kernel.NewULID(), Login: "octo"}
)

// store keeps one account's webhooks in memory. fail names the call that
// answers errDown.
type store struct {
	fail    string
	hooks   map[string]webhooks.Webhook
	secrets map[string]string
	audits  []kernel.AuditEntry
	scope   webhooks.Scope
}

func (s *store) err(call string) error {
	if s.fail == call {
		return errDown
	}
	return nil
}

// key is what w is kept under: its slug, or its ID when an owner has it.
func key(w webhooks.Webhook) string {
	if w.Slug == "" {
		return w.ID.String()
	}
	return w.Slug
}

func (s *store) CreateWebhook(ctx context.Context, w webhooks.Webhook, secret *crypt.Value) error {
	return s.WriteWebhook(ctx, w, secret)
}

func (s *store) WriteWebhook(_ context.Context, w webhooks.Webhook, secret *crypt.Value) error {
	s.hooks[key(w)] = w
	if secret != nil {
		s.secrets[key(w)] = string(secret.Reveal())
	}
	return s.err("write")
}

func (s *store) DeleteWebhook(_ context.Context, _ kernel.AccountID, id kernel.ULID) error {
	for slug, w := range s.hooks {
		if w.ID == id {
			delete(s.hooks, slug)
		}
	}
	return s.err("delete")
}

func (s *store) NamedWebhook(_ context.Context, account kernel.AccountID, slug string, _ webhooks.Lock) (webhooks.Webhook, error) {
	w, ok := s.hooks[slug]
	if !ok || account != caller.AccountID {
		return w, webhooks.ErrNotFound
	}
	return w, s.err("read")
}

func (s *store) SetWebhookHeaders(_ context.Context, w webhooks.Webhook, headers []webhooks.Header) error {
	for _, h := range headers {
		w.Headers = webhooks.Labels(append(w.Headers, h.Name))
	}
	s.hooks[w.Slug] = w
	return s.err("headers")
}

func (s *store) DeleteWebhookHeaders(_ context.Context, w webhooks.Webhook, names []string) ([]string, error) {
	var removed []string
	for _, name := range names {
		if slices.Contains(w.Headers, name) {
			removed = append(removed, name)
		}
	}
	return removed, s.err("headers")
}

func (s *store) SearchWebhooks(_ context.Context, _ kernel.AccountID, _ search.Input, scope webhooks.Scope) (search.Result[webhooks.Webhook], error) {
	s.scope = scope
	return search.Result[webhooks.Webhook]{}, s.err("search")
}

func (s *store) SuggestWebhooks(_ context.Context, _ kernel.AccountID, _ search.SuggestionsInput, scope webhooks.Scope) (search.Suggestions, error) {
	s.scope = scope
	return search.Suggestions{}, s.err("search")
}

func (s *store) CountNamedWebhooks(context.Context, kernel.AccountID) (int64, error) {
	return 1 << 40, s.err("count")
}

func (s *store) WebhookInSpace(_ context.Context, _ kernel.AccountID, space kernel.ULID) (bool, error) {
	for _, w := range s.hooks {
		if w.Space == space {
			return true, nil
		}
	}
	return false, s.err("space")
}

func (s *store) WebhooksIn(_ context.Context, _ kernel.AccountID, spaces []kernel.ULID) ([]webhooks.Labelled, error) {
	var out []webhooks.Labelled
	for _, w := range s.hooks {
		if slices.Contains(spaces, w.Space) {
			out = append(out, webhooks.Labelled{Slug: w.Slug, Labels: w.Labels})
		}
	}
	return out, s.err("reach")
}

func (s *store) Audit(_ context.Context, e kernel.AuditEntry) error {
	s.audits = append(s.audits, e)
	return s.err("audit")
}

// tree is an account's spaces: top, which team inherits from, and apart,
// which inherits nothing. gone is found and can't be held.
type tree struct {
	accessapi.Spaces
	fail                   string
	top, team, apart, gone kernel.ULID
}

func (s *tree) Find(_ context.Context, _ kernel.AccountID, slug string) (kernel.ULID, error) {
	if s.fail == "find" {
		return kernel.ULID{}, errDown
	}
	id, ok := map[string]kernel.ULID{"top": s.top, "team": s.team, "apart": s.apart, "gone": s.gone}[slug]
	if !ok {
		return id, accessapi.ErrNoSpace
	}
	return id, nil
}

func (s *tree) Hold(_ context.Context, _ kernel.AccountID, space kernel.ULID) error {
	if space == s.gone {
		return accessapi.ErrNoSpace
	}
	if s.fail == "hold" {
		return errDown
	}
	return nil
}

func (s *tree) Tree(context.Context, kernel.AccountID) ([]accessapi.SpaceNode, error) {
	if s.fail == "tree" {
		return nil, errDown
	}
	return []accessapi.SpaceNode{
		{ID: s.top, Slug: "top"},
		{ID: s.team, Slug: "team", Parent: s.top, Inherit: true},
		{ID: s.apart, Slug: "apart", Parent: s.team},
	}, nil
}

// authz lets the caller do what may lists.
type authz struct {
	accessapi.Authorizer
	may  map[kernel.ULID][]accessapi.Action
	fail accessapi.Action
}

func (a *authz) Authorize(_ context.Context, _ kernel.Principal, action accessapi.Action, space kernel.ULID) (bool, error) {
	if a.fail == action {
		return false, errDown
	}
	return slices.Contains(a.may[space], action), nil
}

func (a *authz) Reachable(context.Context, kernel.Principal, accessapi.Action) ([]kernel.ULID, error) {
	if a.fail != "" {
		return nil, errDown
	}
	return []kernel.ULID{{1}}, nil
}

type fixture struct {
	*webhooks.Service
	stacks  *stacks
	modules *modules
	store   *store
	spaces  *tree
	authz   *authz
}

func newFixture() *fixture {
	f := &fixture{
		store:  &store{hooks: map[string]webhooks.Webhook{}, secrets: map[string]string{}},
		stacks: &stacks{}, modules: &modules{},
		spaces: &tree{top: kernel.NewULID(), team: kernel.NewULID(), apart: kernel.NewULID(), gone: kernel.NewULID()},
	}
	admin := []accessapi.Action{accessapi.ActionSpaceRead, accessapi.ActionSpaceAdmin}
	f.authz = &authz{may: map[kernel.ULID][]accessapi.Action{f.spaces.top: admin, f.spaces.team: admin, f.spaces.gone: admin}}
	f.Service = webhooks.New(webhooks.Deps{
		Store: f.store, Spaces: f.spaces, Authz: f.authz, Stacks: f.stacks, Modules: f.modules, Now: func() time.Time { return then },
		Atomic: func(ctx context.Context, run func(context.Context) error) error { return run(ctx) },
	})
	return f
}

func input() webhooks.Input {
	secret := "signing-secret"
	return webhooks.Input{
		Name: "Pager", Space: "top", Endpoint: "https://hooks.example.com", Enabled: true, Labels: []string{"b", "a", "b"}, Secret: &secret,
	}
}

func (f *fixture) pager(t *testing.T) webhooks.Webhook {
	t.Helper()
	w, err := f.Create(t.Context(), caller, input())
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func headers(pairs ...string) []webhooks.Header {
	var out []webhooks.Header
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, webhooks.Header{Name: pairs[i], Value: crypt.NewValue([]byte(pairs[i+1]))})
	}
	return out
}

func TestUnitAWebhooksIDComesFromItsName(t *testing.T) {
	for name, want := range map[string]string{
		"iw Ünï Name!": "iw-uni-name", "Pager": "pager", "  Équipe ﬁnance  2 ": "equipe-finance-2", "a_b--c": "a-b-c",
	} {
		in := input()
		in.Name = name
		w, err := newFixture().Create(t.Context(), caller, in)
		if err != nil || w.Slug != want {
			t.Errorf("%q makes %q, %v; want %q", name, w.Slug, err, want)
		}
	}
}

func TestUnitWhatAWebhookCannotHold(t *testing.T) {
	for name, tc := range map[string]struct {
		change  func(*webhooks.Input)
		pointer string
		message string
	}{
		"no name":         {func(in *webhooks.Input) { in.Name = " " }, "/name", "name must not be empty"},
		"no ID":           {func(in *webhooks.Input) { in.Name = "!?" }, "/name", "name must hold a letter from a to z or a digit"},
		"no endpoint":     {func(in *webhooks.Input) { in.Endpoint = "" }, "/endpoint", "endpoint must not be empty"},
		"no scheme":       {func(in *webhooks.Input) { in.Endpoint = "example.com" }, "/endpoint", `endpoint must be a valid URL (parse "example.com": invalid URI for request)`},
		"ftp":             {func(in *webhooks.Input) { in.Endpoint = "ftp://example.com" }, "/endpoint", `endpoint must be a valid URL (the scheme "ftp" is not http or https)`},
		"no host":         {func(in *webhooks.Input) { in.Endpoint = "https:///path" }, "/endpoint", "endpoint must be a valid URL (the host is missing)"},
		"password":        {func(in *webhooks.Input) { in.Endpoint = "https://user:hidden@example.com" }, "/endpoint", "endpoint must not hold a user name or a password; set a secret header named Authorization instead"},
		"user name":       {func(in *webhooks.Input) { in.Endpoint = "https://token@example.com" }, "/endpoint", "endpoint must not hold a user name or a password; set a secret header named Authorization instead"},
		"an accepted one": {func(in *webhooks.Input) { in.Endpoint = "http://example.com" }, "", ""},
	} {
		f := newFixture()
		in := input()
		tc.change(&in)
		_, err := f.Create(t.Context(), caller, in)
		if tc.message == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		f.pager(t)
		_, updated := f.Update(t.Context(), caller, "pager", kernel.Expect{}, in)
		for _, err := range []error{err, updated} {
			invalid, ok := errors.AsType[*kernel.Invalid](err)
			if !ok || len(invalid.Errors) != 1 || invalid.Errors[0].Pointer != tc.pointer || invalid.Errors[0].Message != tc.message {
				t.Errorf("%s: %+v", name, err)
			}
		}
	}
}

func TestUnitSecretHeaders(t *testing.T) {
	f := newFixture()
	f.pager(t)
	w, err := f.SetHeaders(t.Context(), caller, "pager", headers("X-Both", "one", "x-both", "two"))
	if err != nil || !slices.Equal(w.Headers, []string{"X-Both", "x-both"}) || w.Version != 2 {
		t.Fatalf("set %+v, %v", w, err)
	}
	if w, err = f.DeleteHeaders(t.Context(), caller, "pager", []string{"X-Both", "absent"}); err != nil || !slices.Equal(w.Headers, []string{"x-both"}) || w.Version != 3 {
		t.Errorf("deleted one: %+v, %v", w, err)
	}
	audited := len(f.store.audits)
	f.store.hooks["pager"] = w
	if again, err := f.DeleteHeaders(t.Context(), caller, "pager", []string{"absent"}); err != nil || again.Version != 3 {
		t.Errorf("deleted none: %+v, %v", again, err)
	}
	if same, err := f.SetHeaders(t.Context(), caller, "pager", nil); err != nil || same.Version != 3 || len(f.store.audits) != audited {
		t.Errorf("set none: %+v, %v", same, err)
	}
	for _, tc := range []struct{ name, value, pointer, message string }{
		{"X Both", "v", "/entries/0/key", `invalid key "X Both": whitespace is not allowed`},
		{"X:Both", "v", "/entries/0/key", `invalid key "X:Both": it is not the name of an HTTP header`},
		{"X-Both", "line\r\nX-Other: 1", "/entries/0/value", "the value holds a character an HTTP header can't carry"},
	} {
		_, err := f.SetHeaders(t.Context(), caller, "pager", headers(tc.name, tc.value))
		invalid, ok := errors.AsType[*kernel.Invalid](err)
		if !ok || len(invalid.Errors) != 1 || invalid.Errors[0].Pointer != tc.pointer || invalid.Errors[0].Message != tc.message {
			t.Errorf("%q: %+v", tc.name, err)
		}
	}
}

func TestUnitAnUpdateWithoutASecretKeepsIt(t *testing.T) {
	f := newFixture()
	f.pager(t)
	empty, other := "", "another-secret"
	for _, tc := range []struct {
		secret *string
		want   string
	}{{nil, "signing-secret"}, {&empty, "signing-secret"}, {&other, "another-secret"}} {
		in := input()
		in.Secret = tc.secret
		if _, err := f.Update(t.Context(), caller, "pager", kernel.Expect{}, in); err != nil || f.store.secrets["pager"] != tc.want {
			t.Errorf("the secret is %q, %v; want %q", f.store.secrets["pager"], err, tc.want)
		}
	}
}

func TestUnitRenamingKeepsTheID(t *testing.T) {
	f := newFixture()
	first := f.pager(t)
	in := input()
	in.Name, in.Space = " On call ", "team"
	w, err := f.Update(t.Context(), caller, "pager", kernel.ExpectVersions(1), in)
	if err != nil || w.ID != first.ID || w.Slug != "pager" || w.Name != "On call" || w.Space != f.spaces.team || w.Version != 2 {
		t.Errorf("renamed %+v, %v", w, err)
	}
	if _, err := f.Update(t.Context(), caller, "pager", kernel.ExpectVersions(1), in); !errors.Is(err, kernel.ErrStale) {
		t.Errorf("a stale update: %v", err)
	}
}

func TestUnitNoAuditEntryHoldsASecret(t *testing.T) {
	f := newFixture()
	f.pager(t)
	if _, err := f.Update(t.Context(), caller, "pager", kernel.Expect{}, input()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.SetHeaders(t.Context(), caller, "pager", headers("X-Token", "header-secret")); err != nil {
		t.Fatal(err)
	}
	if _, err := f.DeleteHeaders(t.Context(), caller, "pager", []string{"X-Token"}); err != nil {
		t.Fatal(err)
	}
	run := caller
	run.Kind = kernel.PrincipalRun
	if _, err := f.Delete(t.Context(), run, "pager", kernel.Expect{}); err != nil {
		t.Fatal(err)
	}
	actions := make([]string, 0, len(f.store.audits))
	for _, e := range f.store.audits {
		if text := string(
			e.Body,
		) + string(
			e.AffectedResource.Metadata,
		) + fmt.Sprintf(
			"%+v",
			e,
		); strings.Contains(text, "signing-secret") ||
			strings.Contains(text, "header-secret") {
			t.Errorf("the audit trail holds a secret: %s", text)
		}
		actions = append(actions, e.Actor.Username+" "+e.Action)
	}
	if want := []string{
		"octo named_webhook.create", "octo named_webhook.update", "octo named_webhook.set_headers", "octo named_webhook.delete_headers",
		"infraweave named_webhook.delete",
	}; !slices.Equal(actions, want) {
		t.Errorf("audited %q, want %q", actions, want)
	}
	if got := string(f.store.audits[2].Body); got != `{"headers":["X-Token"]}` {
		t.Errorf("setting a header is audited with %s", got)
	}
}

func TestUnitAKeyIsAuditedByItsID(t *testing.T) {
	f := newFixture()
	key := caller
	key.Login = ""
	if _, err := f.Create(t.Context(), key, input()); err != nil || f.store.audits[0].Actor.Username != key.ActorID.String() {
		t.Errorf("audited %+v, %v", f.store.audits, err)
	}
}

func TestUnitASpaceTheCallerMayNotUse(t *testing.T) {
	f := newFixture()
	f.pager(t)
	to := func(space string) error {
		in := input()
		in.Space = space
		_, err := f.Update(t.Context(), caller, "pager", kernel.Expect{}, in)
		return err
	}
	for _, space := range []string{"apart", "absent", "gone"} {
		if missing, ok := errors.AsType[*webhooks.NoSpace](to(space)); !ok || missing.Error() != fmt.Sprintf("no space %q", space) {
			t.Errorf("space %s: %+v", space, missing)
		}
	}
	f.authz.may[f.spaces.apart] = []accessapi.Action{accessapi.ActionSpaceRead}
	if denied, ok := errors.AsType[*webhooks.Denied](to("apart")); !ok || denied.Action != accessapi.ActionSpaceAdmin || denied.Error() == "" {
		t.Errorf("a space the caller only reads: %+v", denied)
	}
	if err := to("team"); err != nil {
		t.Errorf("a space the caller administers: %v", err)
	}
}

func TestUnitSubjectsCountsAndGuards(t *testing.T) {
	f := newFixture()
	w := f.pager(t)
	if space, err := f.SpaceOf(t.Context(), caller.AccountID, "pager"); err != nil || space != w.Space {
		t.Errorf("space %v, %v", space, err)
	}
	if _, err := f.SpaceOf(t.Context(), caller.AccountID, "absent"); !errors.Is(err, accessapi.ErrNoSubject) {
		t.Errorf("an absent webhook's space: %v", err)
	}
	if n, err := f.Count(t.Context(), caller.AccountID); err != nil || n != 1<<31-1 {
		t.Errorf("count %d, %v", n, err)
	}
	guard := f.SpaceGuard()
	if used, err := guard.SpaceInUse(t.Context(), caller.AccountID, w.Space); err != nil || !used || guard.SpaceEntities() != "webhooks" {
		t.Errorf("in use %v, %v", used, err)
	}
	if lost, err := guard.LostOnMove(t.Context(), accessapi.SpaceMove{}); err != nil || lost != nil {
		t.Errorf("lost %v, %v", lost, err)
	}
	for _, search := range []func() error{
		func() error { _, err := f.Search(t.Context(), caller, search.Input{}); return err },
		func() error { _, err := f.Suggest(t.Context(), caller, search.SuggestionsInput{}); return err },
	} {
		if err := search(); err != nil || len(f.store.scope.Reachable) != 1 || len(f.store.scope.Tree) != 3 {
			t.Errorf("searched %+v, %v", f.store.scope, err)
		}
		f.authz.fail = accessapi.ActionSpaceRead
		if err := search(); !errors.Is(err, errDown) {
			t.Errorf("a search without the caller's roles: %v", err)
		}
		f.authz.fail = ""
	}
}

func TestUnitWebhooksReachThroughInheritingSpaces(t *testing.T) {
	f := newFixture()
	nodes, err := f.spaces.Tree(t.Context(), caller.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	if got := webhooks.Reach(nodes, f.spaces.team); !slices.Equal(got, []kernel.ULID{f.spaces.team, f.spaces.top}) {
		t.Errorf("team reaches %v", got)
	}
	if got := webhooks.Reach(nodes, f.spaces.apart); !slices.Equal(got, []kernel.ULID{f.spaces.apart}) {
		t.Errorf("a space that inherits nothing reaches %v", got)
	}
}

func TestUnitManagementReportsWhatFails(t *testing.T) {
	create := func(f *fixture) error { _, err := f.Create(t.Context(), caller, input()); return err }
	update := func(f *fixture) error {
		in := input()
		in.Space = "team"
		_, err := f.Update(t.Context(), caller, "pager", kernel.Expect{}, in)
		return err
	}
	remove := func(f *fixture) error {
		_, err := f.Delete(t.Context(), caller, "pager", kernel.Expect{})
		return err
	}
	set := func(f *fixture) error {
		_, err := f.SetHeaders(t.Context(), caller, "pager", headers("X", "y"))
		return err
	}
	unset := func(f *fixture) error {
		_, err := f.DeleteHeaders(t.Context(), caller, "pager", []string{"X"})
		return err
	}
	for name, tc := range map[string]struct {
		run  func(*fixture) error
		down func(*fixture)
	}{
		"create, find":   {create, func(f *fixture) { f.spaces.fail = "find" }},
		"create, hold":   {create, func(f *fixture) { f.spaces.fail = "hold" }},
		"create, read":   {create, func(f *fixture) { f.authz.fail = accessapi.ActionSpaceRead }},
		"create, write":  {create, func(f *fixture) { f.store.fail = "write" }},
		"create, audit":  {create, func(f *fixture) { f.store.fail = "audit" }},
		"update, read":   {update, func(f *fixture) { f.store.fail = "read" }},
		"update, find":   {update, func(f *fixture) { f.spaces.fail = "find" }},
		"update, may":    {update, func(f *fixture) { f.authz.fail = accessapi.ActionSpaceAdmin }},
		"update, write":  {update, func(f *fixture) { f.store.fail = "write" }},
		"delete, write":  {remove, func(f *fixture) { f.store.fail = "delete" }},
		"set, write":     {set, func(f *fixture) { f.store.fail = "headers" }},
		"unset, write":   {unset, func(f *fixture) { f.store.fail = "headers" }},
		"search, tree":   {func(f *fixture) error { _, err := f.Search(t.Context(), caller, search.Input{}); return err }, func(f *fixture) { f.spaces.fail = "tree" }},
		"space of, read": {func(f *fixture) error { _, err := f.SpaceOf(t.Context(), caller.AccountID, "pager"); return err }, func(f *fixture) { f.store.fail = "read" }},
		"space in use": {func(f *fixture) error {
			_, err := f.SpaceGuard().SpaceInUse(t.Context(), caller.AccountID, kernel.ULID{})
			return err
		}, func(f *fixture) { f.store.fail = "space" }},
		"count": {func(f *fixture) error { _, err := f.Count(t.Context(), caller.AccountID); return err }, func(f *fixture) { f.store.fail = "count" }},
	} {
		f := newFixture()
		f.pager(t)
		tc.down(f)
		if err := tc.run(f); !errors.Is(err, errDown) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if webhooks.New(webhooks.Deps{}) == nil {
		t.Error("no service on the process clock")
	}
}

func TestUnitAPolicyReachesTheWebhooksOfItsSpaceAndThoseItInheritsFrom(t *testing.T) {
	f := newFixture()
	f.pager(t)
	for space, want := range map[kernel.ULID]int{f.spaces.top: 1, f.spaces.team: 1, f.spaces.apart: 0} {
		if got, err := f.ReachableFrom(t.Context(), caller.AccountID, space); err != nil || len(got) != want {
			t.Errorf("reached %+v, %v, want %d", got, err, want)
		}
	}
	f.spaces.fail = "tree"
	if _, err := f.ReachableFrom(t.Context(), caller.AccountID, f.spaces.top); !errors.Is(err, errDown) {
		t.Errorf("without the spaces: %v", err)
	}
}

func TestUnitAShortSecretIsRefusedUnderFIPS(t *testing.T) {
	in := input()
	short := "short"
	in.Secret = &short
	_, err := newFixture().Create(t.Context(), caller, in)
	invalid, refused := errors.AsType[*kernel.Invalid](err)
	if refused != fips140.Enforced() || (refused && invalid.Errors[0].Pointer != "/secret") {
		t.Errorf("created with %v", err)
	}
}
