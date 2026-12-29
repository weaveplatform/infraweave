package chatting_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/chatting"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// teamsWorld has a chat system whose buttons can be made up by anybody who
// writes a card, and are answered at once.
func teamsWorld() (*world, *chatting.Service) {
	w := &world{rows: map[string]kept{}, may: map[accessapi.Action]bool{}, clock: now, err: errStop}
	d := w.deps()
	d.Name = "Teams"
	d.Genuine = func(_ kernel.AccountID, id kernel.ULID, proof string) bool { return proof == "proof of "+id.String() }
	return w, chatting.New(d)
}

func pressed(verb chatting.Verb) chatting.Request {
	r := request(verb, run.String())
	r.Proof, r.Chat.System = "proof of "+run.String(), accessapi.MicrosoftTeams
	return r
}

func TestUnitAPressIsAnsweredWithWhatItDid(t *testing.T) {
	w, s := teamsWorld()
	w.everything()
	for range 2 {
		out, err := s.Press(t.Context(), "default", "d", pressed(chatting.Confirm))
		if err != nil || out != (chatting.Pressed{Account: account, Run: run}) {
			t.Errorf("answered %+v, %v", out, err)
		}
	}
	if len(w.did) != 1 || len(w.trail) != 1 || len(w.answers)+len(w.jobs) != 0 {
		t.Errorf("did %v, answered %+v, queued %v", w.did, w.answers, w.jobs)
	}
	w.may = map[accessapi.Action]bool{read: true}
	out, err := s.Press(t.Context(), "default", "e", pressed(chatting.Discard))
	if want := strings.ReplaceAll(cannotWrite, "Slack", "Teams"); err != nil || out.Answer.Text != want || len(w.did) != 1 {
		t.Errorf("a reader is answered %+v, %v; did %v", out, err, w.did)
	}
	if out, err := s.Press(t.Context(), "own", "d", pressed(chatting.Confirm)); err != nil || !strings.Contains(out.Answer.Text, "could not find") {
		t.Errorf("a team without an account is answered %+v, %v", out, err)
	}
	w.fail = "keep"
	if _, err := s.Press(t.Context(), "default", "f", pressed(chatting.Confirm)); !errors.Is(err, errStop) {
		t.Errorf("a store that is away = %v", err)
	}
}

func TestUnitAPressThatFailsForNowIsFinishedByItsJob(t *testing.T) {
	w, s := teamsWorld()
	w.everything()
	w.fail = "act"
	out, err := s.Press(t.Context(), "default", "d", pressed(chatting.Confirm))
	if err != nil || !strings.Contains(out.Answer.Text, "still working") || len(w.jobs) != 1 || len(w.trail) != 0 {
		t.Fatalf("answered %+v, %v; queued %v", out, err, w.jobs)
	}
	w.fail, w.did = "", nil
	if err := s.Act(t.Context(), job(w.jobs[0], 1)); err != nil || len(w.did) != 1 || len(w.trail) != 1 {
		t.Errorf("the job did %v, %v", w.did, err)
	}
	w.fail = "act"
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if _, err := s.Press(ctx, "default", "e", pressed(chatting.Confirm)); err != nil || len(w.jobs) != 2 {
		t.Errorf("a press whose caller left = %v; queued %v", err, w.jobs)
	}
	w.fail, w.err = "act", errStop
	w.jobs = nil
	failing := w.deps()
	failing.Enqueue = func(context.Context, chatting.Key) error { return errStop }
	if _, err := chatting.New(failing).Press(t.Context(), "default", "f", pressed(chatting.Confirm)); !errors.Is(err, errStop) {
		t.Errorf("a queue that is away = %v", err)
	}
}

func TestUnitAButtonWhoseDataWasChangedIsRefused(t *testing.T) {
	for name, change := range map[string]func(*chatting.Request){
		"another run":  func(r *chatting.Request) { r.Subject = test.String() },
		"no proof":     func(r *chatting.Request) { r.Proof = "" },
		"no run":       func(r *chatting.Request) { r.Subject = "nonsense" },
		"another verb": func(r *chatting.Request) { r.Verb = "approve" },
	} {
		w, s := teamsWorld()
		w.everything()
		r := pressed(chatting.Confirm)
		change(&r)
		out, err := s.Press(t.Context(), "default", "d", r)
		if err != nil || out.Answer.Text != strings.ReplaceAll(notFound, "Slack", "Teams") || len(w.did) != 0 {
			t.Errorf("%s: answered %+v, %v; did %v", name, out, err, w.did)
		}
	}
}

func TestUnitInTeamsAPolicyIsAskedAboutThePersonsTenant(t *testing.T) {
	for name, person := range map[string]accessapi.ChatUser{
		"of the connected tenant": {Team: "tenant", InTeam: true}, "of another tenant": {Team: "other"}, "a guest": {},
	} {
		w, s := teamsWorld()
		w.everything()
		w.person = person
		if _, err := s.Press(t.Context(), "default", "d", pressed(chatting.Confirm)); err != nil {
			t.Fatal(err)
		}
		if w.asked.Team != (accessapi.ChatPlace{ID: person.Team}) {
			t.Errorf("%s is asked about with %+v", name, w.asked.Team)
		}
	}
}

func TestUnitAPersonInAChannelTheBotIsNotInIsTold(t *testing.T) {
	w, s := teamsWorld()
	w.everything()
	w.fail, w.err = "person", chatting.ErrNoChannel
	if err := w.ask(t, s, request(chatting.Trigger, "infra")); err != nil || len(w.answers) != 1 || !strings.HasPrefix(w.answers[0].Text, `Could not find channel ID "C1"`) {
		t.Errorf("answered %+v, %v", w.answers, err)
	}
	if !slices.Equal(w.did, nil) {
		t.Errorf("did %v", w.did)
	}
}
