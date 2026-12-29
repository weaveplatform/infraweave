package chat

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/chat/front"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/chat/workbench"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
)

// threadPolicy shows every run in a channel, all in one thread.
const threadPolicy = `package infraweave
teams contains {"channel_id": %q, "thread_key": "chat-check"} if input.run_updated
`

// slow is meant to be longer than Teams waits for the answer to a button.
// Microsoft documents a wait for the answer to a dialog, five seconds and two
// more attempts, and none for a button.
//
// ref: https://learn.microsoft.com/en-us/microsoftteams/platform/messaging-extensions/how-to/action-commands/respond-to-task-module-submit
const slow = 15 * time.Second

// teamsOwnSteps are what Teams does that Slack does not.
func teamsOwnSteps(w *walk) []step {
	return []step{
		{"An answer inside a thread is private", false, w.privateReply},
		{"Where Teams refuses a private answer, a reply takes its place", false, w.fallback},
		{"A reply in a thread changes in place", false, w.editedReply},
		{"A button that is answered late counts once", false, w.slowPress},
	}
}

func (w *walk) privateReply(ctx context.Context) (result, string, error) {
	if ok, err := w.does(ctx, "Open the thread of the run's message, and reply there with:\n\n    @infraweave help", front.Command, "help"); err != nil || !ok {
		return ended(neverCame, err)
	}
	return w.answered(ctx, "the list of commands, in that thread,")
}

// fallback passes when an earlier answer took the way that infraweave has for
// a refused private one. Microsoft documents nothing that makes Teams refuse
// one to a member of the channel, so the check cannot ask for it.
func (w *walk) fallback(context.Context) (result, string, error) {
	switch {
	case w.public:
		return passed, "An answer for one person came as a reply that the channel can see.", nil
	case w.private:
		return notSeen, "Teams took every private answer.", nil
	}
	return notSeen, "No answer for one person came.", nil
}

func (w *walk) editedReply(ctx context.Context) (result, string, error) {
	policy := map[string]string{"name": workbench.Stack, "type": "NOTIFICATION", "space": workbench.Space, "body": fmt.Sprintf(threadPolicy, w.channel)}
	if ok, err := w.api(ctx, http.MethodPost, "/policies", policy, nil); err != nil || !ok {
		return ended(refusedByAPI, err)
	}
	const unplanned = "A run did not come to wait for confirmation."
	if ok, err := w.trigger(ctx); err != nil || !ok {
		return ended(unplanned, err)
	}
	if ok, err := w.api(ctx, http.MethodPost, "/stacks/"+workbench.Stack+"/runs/discard", map[string]string{"run": w.run}, nil); err != nil || !ok {
		return ended(refusedByAPI, err)
	}
	if ok, err := w.trigger(ctx); err != nil || !ok {
		return ended(unplanned, err)
	}
	return w.sees(
		ctx,
		"Two runs have started. Is the second one's message a reply in the thread of the first one's, only once, and did that reply change in place until it waited for confirmation?",
	)
}

func (w *walk) slowPress(ctx context.Context) (result, string, error) {
	if w.run == "" {
		return failed, "There was no run to act on.", nil
	}
	n := len(w.in.Requests())
	w.in.Hold(slow)
	w.op.Say(
		fmt.Sprintf(
			"On the reply about the second run, choose Discard, once. infraweave does it at once, but the answer reaches Teams only after %s.",
			slow,
		),
	)
	if ok, err := w.asked(ctx, n, front.Press, discard); err != nil || !ok {
		return ended(neverCame, err)
	}
	if ok, err := w.reaches(ctx, "DISCARDED"); err != nil || !ok {
		return ended("The run was not discarded.", err)
	}
	// Teams' own further attempts come while the first answer is held.
	wait := time.NewTimer(slow)
	defer wait.Stop()
	select {
	case <-ctx.Done():
		return failed, "", context.Cause(ctx) //nolint:wrapcheck // the interrupt as it is
	case <-wait.C:
	}
	attempts := 0
	for _, r := range w.in.Requests()[n:] {
		if r.Kind == front.Press {
			attempts++
		}
	}
	times, err := w.times(ctx, "DISCARDED")
	if err != nil {
		w.tell(err)
		return failed, refusedByAPI, nil
	}
	if ok, err := w.byPerson(ctx, "DISCARDED"); err != nil || !ok || times != 1 {
		return ended("The run was not discarded once by the person who pressed.", err)
	}
	how, note, err := w.sees(ctx, "Teams may have shown an error of its own. Does the reply now say DISCARDED, without the buttons Confirm and Discard?")
	if err == nil && how == passed {
		note = "Teams sent the press once."
		if attempts > 1 {
			note = "Teams sent the press more than once."
		}
	}
	return how, note, err
}

// byPerson is whether somebody of the service brought the run into state.
func (w *walk) byPerson(ctx context.Context, state api.RunState) (bool, error) {
	var run api.Run
	if ok, err := w.api(ctx, http.MethodGet, "/runs/"+w.run, nil, &run); err != nil || !ok {
		return false, err
	}
	for _, t := range run.History {
		if t.State == state && t.Username != nil && strings.HasPrefix(*t.Username, w.service.person) {
			return true, nil
		}
	}
	return false, nil
}
