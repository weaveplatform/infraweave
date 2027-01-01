package chatting_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/chatting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/posting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	registryapi "github.com/weaveplatform/infraweave/internal/registry/api"
	runsapi "github.com/weaveplatform/infraweave/internal/runs/api"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

var (
	errStop = errors.New("stop")
	now     = time.Date(2026, 5, 4, 3, 2, 1, 0, time.UTC)
	account = kernel.NewAccountID()
	stack   = stacksapi.Stack{ID: kernel.NewULID(), Slug: "infra", Space: kernel.NewULID()}
	module  = registryapi.Module{ID: kernel.NewULID(), Slug: "vpc", Space: kernel.NewULID()}
	run     = kernel.NewULID()
	test    = kernel.NewULID()
)

type kept struct {
	r    chatting.Request
	done *chatting.Answer
}

type by struct {
	actor   string
	details map[string]string
}

// world is every port of the service. fail names the call that answers err.
type world struct {
	rows  map[string]kept
	jobs  []chatting.Key
	did   []string
	trail []kernel.AuditEntry
	// by is who each change was made by, as its audit entry says.
	by      []by
	answers []chatting.Answer
	asked   accessapi.ChatRequest
	may     map[accessapi.Action]bool
	member  kernel.MemberID
	denied  bool
	clock   time.Time
	fail    string
	err     error
	pruned  time.Time
	// person says where the person belongs.
	person accessapi.ChatUser
	// other is the answer another job commits before this one holds a request.
	other *chatting.Answer
}

func (w *world) at(call string) error {
	if w.fail == call {
		return w.err
	}
	return nil
}

func (w *world) Account(_ context.Context, app, team string) (kernel.AccountID, bool, error) {
	return account, app == "default" && team == "T1", w.at("account")
}

func (w *world) KeepRequest(_ context.Context, key chatting.Key, r chatting.Request, _ time.Time) (bool, error) {
	if _, ok := w.rows[key.Digest]; ok {
		return false, w.at("keep")
	}
	w.rows[key.Digest] = kept{r: r}
	return true, w.at("keep")
}

func (w *world) Request(_ context.Context, key chatting.Key) (chatting.Request, *chatting.Answer, bool, error) {
	k, ok := w.rows[key.Digest]
	return k.r, k.done, ok, w.at("request")
}

func (w *world) HoldRequest(_ context.Context, key chatting.Key) (*chatting.Answer, error) {
	if w.other != nil {
		k := w.rows[key.Digest]
		k.done = w.other
		w.rows[key.Digest] = k
	}
	return w.rows[key.Digest].done, w.at("hold")
}

func (w *world) AnswerRequest(_ context.Context, key chatting.Key, a chatting.Answer) error {
	k := w.rows[key.Digest]
	k.done = &a
	w.rows[key.Digest] = k
	return w.at("done")
}

func (w *world) PruneRequests(_ context.Context, before time.Time) error {
	w.pruned = before
	return w.at("prune")
}

func (w *world) Subscribe(_ context.Context, _ kernel.AccountID, o webhooks.Owner, c posting.Channel, _ time.Time) error {
	w.did = append(w.did, "subscribe "+c.ID+" "+c.Name)
	if o.ID != stack.ID {
		return errStop
	}
	return w.at("subscribe")
}

func (w *world) Unsubscribe(_ context.Context, _ kernel.AccountID, _ webhooks.Owner, channel string) error {
	w.did = append(w.did, "unsubscribe "+channel)
	return w.at("unsubscribe")
}

func (w *world) Audit(ctx context.Context, e kernel.AuditEntry) error {
	w.by = append(w.by, by{e.Actor.Username, audit.Details(ctx)})
	w.trail = append(w.trail, e)
	return w.at("audit")
}

func (w *world) Person(_ context.Context, r accessapi.ChatRequest) (accessapi.ChatUser, error) {
	return accessapi.ChatUser{ID: r.User.ID, DisplayName: "grace\u202e", Admin: new(true), Team: w.person.Team, InTeam: w.person.InTeam}, w.at("person")
}

func (w *world) Channel(_ context.Context, r accessapi.ChatRequest) (posting.Channel, error) {
	return posting.Channel{ID: r.Channel.ID, Name: "ops"}, w.at("channel")
}

func (w *world) Answer(_ context.Context, _ kernel.AccountID, address string, a chatting.Answer) error {
	if address != "/commands/1" {
		return errStop
	}
	w.answers = append(w.answers, a)
	return w.at("answer")
}

func (w *world) Show(_ context.Context, _ kernel.AccountID, channel, message string, id kernel.ULID, shown bool) error {
	w.did = append(w.did, map[bool]string{true: "show ", false: "hide "}[shown]+channel+" "+message+" "+id.String())
	return w.at("show")
}

func (w *world) AuthorizeChat(_ context.Context, r accessapi.ChatRequest) (accessapi.ChatAccess, error) {
	w.asked = r
	login := ""
	if !w.member.IsZero() {
		login = "alice"
	}
	return accessapi.NewChatAccess(w.member, login, func(a accessapi.Action, space kernel.ULID) bool {
		return w.may[a] && (space == stack.Space || space == module.Space)
	}), w.at("access")
}

func (w *world) act(ctx context.Context, p kernel.Principal, what string) error {
	w.by = append(w.by, by{audit.ActorOf(p).Username, audit.Details(ctx)})
	w.did = append(w.did, what+" as "+p.Login)
	return w.at("act")
}

func (w *world) Trigger(ctx context.Context, p kernel.Principal, slug string) (kernel.ULID, error) {
	return run, w.act(ctx, p, "trigger "+slug)
}

func (w *world) Confirm(ctx context.Context, p kernel.Principal, slug string, _ kernel.ULID) error {
	return w.act(ctx, p, "confirm "+slug)
}

func (w *world) Discard(ctx context.Context, p kernel.Principal, slug string, _ kernel.ULID) error {
	return w.act(ctx, p, "discard "+slug)
}

func (w *world) Card(_ context.Context, _ kernel.AccountID, id kernel.ULID) (runsapi.RunCard, error) {
	switch id {
	case run:
		return runsapi.RunCard{ID: id, Stack: stack.ID}, w.at("card")
	case test:
		return runsapi.RunCard{ID: id, Stack: module.ID, IsModule: true}, nil
	}
	return runsapi.RunCard{}, runsapi.ErrCheckRunNotFound
}

func (*world) ChangedResources(context.Context, kernel.AccountID, kernel.ULID, int) (runsapi.ChangedResources, error) {
	return runsapi.ChangedResources{}, errStop
}

type stacks struct {
	stacksapi.Stacks
	w *world
}

func (s stacks) Get(context.Context, kernel.AccountID, kernel.ULID) (stacksapi.Stack, error) {
	return stack, s.w.at("stack")
}

func (s stacks) BySlug(_ context.Context, _ kernel.AccountID, slug string) (stacksapi.Stack, error) {
	if slug != stack.Slug {
		return stacksapi.Stack{}, stacksapi.ErrNotFound
	}
	return stack, s.w.at("stack")
}

func (s stacks) Hold(context.Context, kernel.AccountID, kernel.ULID) error {
	return s.w.at("hold stack")
}

type modules struct{ registryapi.Modules }

func (modules) Get(context.Context, kernel.AccountID, kernel.ULID) (registryapi.Module, error) {
	return module, nil
}

func newWorld() (*world, *chatting.Service) {
	w := &world{rows: map[string]kept{}, may: map[accessapi.Action]bool{}, clock: now, err: errStop}
	return w, chatting.New(w.deps())
}

func (w *world) deps() chatting.Deps {
	return chatting.Deps{
		Name: "Slack", Docs: "https://docs.example.com/slack", Store: w, System: w, Messages: w, Access: w, Runs: w, Cards: w,
		Stacks: stacks{w: w}, Modules: modules{},
		Allowed: func(context.Context, kernel.AccountID) (bool, error) { return !w.denied, w.at("allowed") },
		// The rows and the trail go back as a transaction's would.
		Atomic: func(ctx context.Context, do func(context.Context) error) error {
			rows, trail := maps.Clone(w.rows), slices.Clone(w.trail)
			err := do(ctx)
			if err != nil {
				w.rows, w.trail = rows, trail
			}
			return err
		},
		Enqueue: func(_ context.Context, key chatting.Key) error {
			w.jobs = append(w.jobs, key)
			return w.at("enqueue")
		},
		Now: func() time.Time { return w.clock },
	}
}

const (
	read  = accessapi.ActionSpaceRead
	write = accessapi.ActionRunTrigger
)

func (w *world) allow(actions ...accessapi.Action) {
	for _, a := range actions {
		w.may[a] = true
	}
}

func (w *world) everything() {
	w.allow(read, write, accessapi.ActionRunConfirm, accessapi.ActionRunDiscard)
}

func request(verb chatting.Verb, subject string) chatting.Request {
	return chatting.Request{Verb: verb, Subject: subject, Message: "ts-1", Address: "/commands/1", Chat: accessapi.ChatRequest{
		System: accessapi.Slack, Command: "/infraweave", Channel: accessapi.ChatPlace{ID: "C1", Name: "privategroup"},
		Team: accessapi.ChatPlace{ID: "T1"}, User: accessapi.ChatUser{ID: "U1", DisplayName: "g.hopper"},
	}}
}

func job(key chatting.Key, attempt int) queue.Job {
	payload, _ := json.Marshal(key) //nolint:errchkjson // a key always encodes
	return queue.Job{Account: key.Account.ULID, Payload: payload, Attempt: attempt, MaxAttempts: 3}
}

// ask receives r and runs its job.
func (w *world) ask(t *testing.T, s *chatting.Service, r chatting.Request) error {
	t.Helper()
	digest := kernel.NewULID().String()
	if now, err := s.Receive(t.Context(), "default", digest, r); err != nil || now != "" {
		t.Fatal(now, err)
	}
	return s.Act(t.Context(), job(w.jobs[len(w.jobs)-1], 1))
}

const (
	cannotRead  = "You are not allowed to read this Stack, please adjust Slack permissions in your login policy or user management"
	cannotWrite = "You are not allowed to write to this Stack, please adjust Slack permissions in your login policy or user management"
	notFound    = "Sorry, we could not find the stack or Slack integration"
)

func TestUnitEachRequestIsAnsweredAsTheTableSays(t *testing.T) {
	person := " as Slack user U1 (grace)"
	for what, c := range map[string]struct {
		verb    chatting.Verb
		subject string
		allow   []accessapi.Action
		want    chatting.Answer
		did     string
	}{
		"subscribe":              {chatting.Subscribe, "infra", []accessapi.Action{read}, chatting.Answer{Text: "Subscribed to infra", Public: true}, "subscribe C1 ops"},
		"unsubscribe":            {chatting.Unsubscribe, "infra", []accessapi.Action{read}, chatting.Answer{Text: "Unsubscribed from infra", Public: true}, "unsubscribe C1"},
		"trigger":                {chatting.Trigger, "infra", []accessapi.Action{write}, chatting.Answer{}, "trigger infra" + person},
		"confirm":                {chatting.Confirm, run.String(), []accessapi.Action{accessapi.ActionRunConfirm}, chatting.Answer{}, "confirm infra" + person},
		"discard":                {chatting.Discard, run.String(), []accessapi.Action{accessapi.ActionRunDiscard}, chatting.Answer{}, "discard infra" + person},
		"show":                   {chatting.Show, run.String(), []accessapi.Action{read}, chatting.Answer{}, "show C1 ts-1 " + run.String()},
		"hide a module's":        {chatting.Hide, test.String(), []accessapi.Action{read}, chatting.Answer{}, "hide C1 ts-1 " + test.String()},
		"subscribe unread":       {chatting.Subscribe, "infra", nil, chatting.Answer{Text: cannotRead}, ""},
		"unsubscribe unread":     {chatting.Unsubscribe, "infra", nil, chatting.Answer{Text: cannotRead}, ""},
		"show unread":            {chatting.Show, run.String(), nil, chatting.Answer{Text: cannotRead}, ""},
		"trigger with read":      {chatting.Trigger, "infra", []accessapi.Action{read}, chatting.Answer{Text: cannotWrite}, ""},
		"confirm with read":      {chatting.Confirm, run.String(), []accessapi.Action{read}, chatting.Answer{Text: cannotWrite}, ""},
		"discard with read":      {chatting.Discard, run.String(), []accessapi.Action{read}, chatting.Answer{Text: cannotWrite}, ""},
		"an unknown stack":       {chatting.Trigger, "other", []accessapi.Action{write}, chatting.Answer{Text: notFound}, ""},
		"another account's run":  {chatting.Confirm, kernel.NewULID().String(), []accessapi.Action{accessapi.ActionRunConfirm}, chatting.Answer{Text: notFound}, ""},
		"a button without a run": {chatting.Show, "nonsense", []accessapi.Action{read}, chatting.Answer{Text: notFound}, ""},
		"no verb":                {"approve", run.String(), []accessapi.Action{read, write}, chatting.Answer{Text: notFound}, ""},
	} {
		w, s := newWorld()
		w.allow(c.allow...)
		if err := w.ask(t, s, request(c.verb, c.subject)); err != nil {
			t.Errorf("%s: %v", what, err)
		}
		want := []chatting.Answer{c.want}
		if c.want.Text == "" {
			want = nil
		}
		if did := strings.Join(w.did, "; "); did != c.did || !slices.Equal(w.answers, want) {
			t.Errorf("%s: did %q and answered %+v, want %q and %+v", what, did, w.answers, c.did, want)
		}
	}
}

func TestUnitHelpAndWhatHasNoAccountAreAnsweredAtOnce(t *testing.T) {
	w, s := newWorld()
	text, err := s.Receive(t.Context(), "default", "d", request(chatting.Help, ""))
	for _, line := range []string{"/infraweave subscribe <stack>", "/infraweave unsubscribe <stack>", "/infraweave trigger <stack>", "/infraweave help", "https://docs.example.com/slack"} {
		if err != nil || !strings.Contains(text, line) {
			t.Errorf("help = %q, %v, want %q", text, err, line)
		}
	}
	if text, err := s.Receive(t.Context(), "own", "d", request(chatting.Trigger, "infra")); err != nil || text != notFound {
		t.Errorf("no account = %q, %v", text, err)
	}
	if len(w.jobs)+len(w.rows) != 0 {
		t.Errorf("kept %+v", w.rows)
	}
	for text, want := range map[string]string{
		"subscribe infra": "subscribe infra", " Trigger  infra ": "trigger infra", "unsubscribe infra": "unsubscribe infra",
		"": "help ", "help": "help ", "subscribe": "help ", "trigger a b": "help ", "confirm x": "help ", "help me": "help ", "approve x": "help ",
	} {
		if verb, stack := chatting.Command(text); string(verb)+" "+stack != want {
			t.Errorf("%q asks for %s %q", text, verb, stack)
		}
	}
}

func TestUnitARequestSentTwiceActsOnce(t *testing.T) {
	w, s := newWorld()
	w.everything()
	for range 2 {
		if _, err := s.Receive(t.Context(), "default", "d", request(chatting.Trigger, "infra")); err != nil {
			t.Fatal(err)
		}
	}
	if len(w.jobs) != 1 {
		t.Fatalf("%d jobs", len(w.jobs))
	}
	w.other = &chatting.Answer{Text: "done already"}
	if err := s.Act(t.Context(), job(w.jobs[0], 1)); err != nil || len(w.did) != 0 || len(w.answers) != 1 {
		t.Errorf("beside another job: did %v, %v", w.did, err)
	}
	w.other, w.rows["d"] = nil, kept{r: w.rows["d"].r}
	// The job runs again when its server died before the queue knew.
	for range 2 {
		if err := s.Act(t.Context(), job(w.jobs[0], 1)); err != nil {
			t.Fatal(err)
		}
	}
	if len(w.did) != 1 {
		t.Errorf("did %v", w.did)
	}
}

func TestUnitAChangeNamesThePersonAndTheManagedUser(t *testing.T) {
	w, s := newWorld()
	w.everything()
	if err := w.ask(t, s, request(chatting.Confirm, run.String())); err != nil {
		t.Fatal(err)
	}
	w.member = kernel.NewMemberID()
	if err := w.ask(t, s, request(chatting.Trigger, "infra")); err != nil {
		t.Fatal(err)
	}
	if err := w.ask(t, s, request(chatting.Subscribe, "infra")); err != nil {
		t.Fatal(err)
	}
	for i, managed := range []string{"", "alice", "alice"} {
		want := by{"slack::U1", map[string]string{
			"system": "SLACK", "userID": "U1", "channelID": "C1", "displayName": "grace", "managedUser": managed,
		}}
		if !reflect.DeepEqual(w.by[i], want) {
			t.Errorf("change %d was by %+v, want %+v", i, w.by[i], want)
		}
	}
	// The runs domain records what is done to a run.
	if len(w.trail) != 1 || w.trail[0].Action != audit.StackChatSubscribe || w.trail[0].AffectedResource.ID != stack.ID.String() {
		t.Errorf("recorded %+v", w.trail)
	}
	if w.asked.Account != account || w.asked.Channel.ID != "C1" || w.asked.User.Admin == nil || !w.asked.At.Equal(now) {
		t.Errorf("asked %+v", w.asked)
	}
}

// TestUnitThePolicyIsAskedAboutThePersonsWorkspace has a button in a shared
// channel, which Slack sends with the connected workspace whoever pressed it.
func TestUnitThePolicyIsAskedAboutThePersonsWorkspace(t *testing.T) {
	connected := accessapi.ChatPlace{ID: "T1", Name: "acme"}
	for name, tc := range map[string]struct {
		person accessapi.ChatUser
		want   accessapi.ChatPlace
	}{
		"of the connected workspace": {accessapi.ChatUser{Team: "T1", InTeam: true}, connected},
		"of its organization":        {accessapi.ChatUser{Team: "T8", InTeam: true}, connected},
		"of another company":         {accessapi.ChatUser{Team: "T9"}, accessapi.ChatPlace{ID: "T9"}},
		"of no stated workspace":     {accessapi.ChatUser{}, accessapi.ChatPlace{}},
	} {
		w, s := newWorld()
		w.everything()
		w.person = tc.person
		r := request(chatting.Confirm, run.String())
		r.Chat.Team = connected
		if err := w.ask(t, s, r); err != nil {
			t.Fatal(err)
		}
		if w.asked.Team != tc.want {
			t.Errorf("a person %s is asked about with the workspace %+v, want %+v", name, w.asked.Team, tc.want)
		}
	}
}

func TestUnitARefusedActionIsExplained(t *testing.T) {
	for _, keep := range []bool{false, true} {
		w, s := newWorld()
		w.everything()
		w.fail, w.err = "act", &runsapi.ActionRefused{Detail: "The run is CONFIRMED.", Keep: keep}
		if err := w.ask(t, s, request(chatting.Confirm, run.String())); err != nil {
			t.Fatal(err)
		}
		if len(w.trail) != 0 || !slices.Equal(w.answers, []chatting.Answer{{Text: "The run is CONFIRMED."}}) {
			t.Errorf("answered %+v and recorded %+v", w.answers, w.trail)
		}
	}
	for fail, c := range map[string]struct {
		err  error
		verb chatting.Verb
		want string
	}{
		"channel":    {chatting.ErrNoChannel, chatting.Subscribe, `Could not find channel ID "C1". Have you forgotten to add the infraweave app to a private channel?`},
		"subscribe":  {posting.ErrNotConnected, chatting.Subscribe, notFound},
		"hold stack": {stacksapi.ErrNotFound, chatting.Subscribe, notFound},
		"person":     {&port.ChatError{System: "Slack", Call: "users.info", Code: "missing_scope"}, chatting.Trigger, "Slack answered missing_scope to users.info"},
		"access":     {errStop, chatting.Trigger, cannotWrite},
	} {
		w, s := newWorld()
		w.everything()
		w.fail, w.err = fail, c.err
		if err := w.ask(t, s, request(c.verb, "infra")); err != nil || !slices.Equal(w.answers, []chatting.Answer{{Text: c.want}}) {
			t.Errorf("%s: answered %+v, %v", fail, w.answers, err)
		}
	}
	w, s := newWorld()
	w.everything()
	w.fail, w.err = "show", &port.Skip{Reason: "The message was deleted in Slack."}
	if err := w.ask(t, s, request(chatting.Show, run.String())); err != nil || w.answers[0].Text != "The message was deleted in Slack." {
		t.Errorf("a deleted message: %+v, %v", w.answers, err)
	}
	w, s = newWorld()
	w.denied = true
	if err := w.ask(t, s, request(chatting.Trigger, "infra")); err != nil || w.answers[0].Text != "The account does not have Slack." || len(w.did) != 0 {
		t.Errorf("without the capability: %+v, %v", w.answers, err)
	}
}

func TestUnitAFailureIsTriedAgainAndThenAdmitted(t *testing.T) {
	for _, fail := range []string{"allowed", "stack", "person", "channel", "act", "audit", "hold", "done"} {
		w, s := newWorld()
		w.everything()
		w.fail = fail
		verb := chatting.Trigger
		if fail == "audit" {
			verb = chatting.Subscribe
		}
		if err := w.ask(t, s, request(verb, "infra")); !errors.Is(err, errStop) || len(w.answers)+len(w.trail) != 0 {
			t.Errorf("%s: %v, answered %+v", fail, err, w.answers)
		}
		if err := s.Act(t.Context(), job(w.jobs[0], 3)); !errors.Is(err, errStop) || len(w.answers) != 1 || !strings.Contains(w.answers[0].Text, "try again") {
			t.Errorf("%s at last: %v, answered %+v", fail, err, w.answers)
		}
	}
	w, s := newWorld()
	w.everything()
	w.fail, w.err = "access", kernel.ErrUnavailable
	if err := w.ask(t, s, request(chatting.Trigger, "infra")); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("an unreachable database = %v", err)
	}
	w.fail = "card"
	if err := w.ask(t, s, request(chatting.Confirm, run.String())); !errors.Is(err, kernel.ErrUnavailable) {
		t.Errorf("an unreachable run = %v", err)
	}
	for _, fail := range []string{"account", "keep", "enqueue"} {
		w, s := newWorld()
		w.fail = fail
		if _, err := s.Receive(t.Context(), "default", "d", request(chatting.Trigger, "infra")); !errors.Is(err, errStop) || len(w.rows) != 0 {
			t.Errorf("%s: %v, kept %+v", fail, err, w.rows)
		}
	}
}

func TestUnitAnAnswerThatFailsRepeatsOnlyTheAnswer(t *testing.T) {
	w, s := newWorld()
	w.everything()
	w.fail, w.err = "answer", &port.ChatError{System: "Slack", Code: "HTTP 429", Later: true, After: time.Second}
	if err := w.ask(t, s, request(chatting.Subscribe, "infra")); err == nil || job(w.jobs[0], 3).Ends(err) {
		t.Errorf("a limit = %v", err)
	}
	w.err = &port.ChatError{System: "Slack", Code: "HTTP 404"}
	if err := s.Act(t.Context(), job(w.jobs[0], 1)); err == nil || !job(w.jobs[0], 1).Ends(err) {
		t.Errorf("an address that is gone = %v", err)
	}
	if len(w.did) != 1 || len(w.answers) != 2 {
		t.Errorf("did %v, answered %+v", w.did, w.answers)
	}
}

func TestUnitAnOldRequestIsNotActedOn(t *testing.T) {
	w, s := newWorld()
	w.everything()
	if _, err := s.Receive(t.Context(), "default", "d", request(chatting.Confirm, run.String())); err != nil {
		t.Fatal(err)
	}
	w.clock = now.Add(31 * time.Minute)
	if err := s.Act(t.Context(), job(w.jobs[0], 1)); err != nil || len(w.did)+len(w.answers) != 0 {
		t.Errorf("did %v and answered %+v, %v", w.did, w.answers, err)
	}
	if err := s.Prune(t.Context()); err != nil || !w.pruned.Equal(w.clock.Add(-chatting.Kept)) {
		t.Errorf("pruned before %s, %v", w.pruned, err)
	}
	gone := chatting.Key{Account: account, Digest: "gone"}
	if err := s.Act(t.Context(), job(gone, 1)); err != nil {
		t.Errorf("a request that is gone = %v", err)
	}
	other := job(gone, 1)
	other.Account = kernel.NewULID()
	if err := s.Act(t.Context(), other); err == nil || !other.Ends(err) {
		t.Errorf("another account's job = %v", err)
	}
}
