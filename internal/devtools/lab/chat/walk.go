package chat

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/chat/front"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/chat/workbench"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/evidence"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/pkg/sdk"
)

// installation is the infraweave under check.
type installation interface {
	// Call sends a request to its API as an admin.
	Call(ctx context.Context, method, path string, in, out any) error
	// Requests are what came in from the service.
	Requests() []front.Request
	// Hold keeps back the answer to the next button.
	Hold(d time.Duration)
}

// patience is how long a step waits before it asks whether to go on waiting,
// and poll how often it looks.
type patience struct{ limit, poll time.Duration }

var usual = patience{limit: 5 * time.Minute, poll: time.Second}

// step is one thing to check. It answers how it went with a note, or an error
// for what ended the check altogether.
type step struct {
	title string
	// needed says that no later step can pass without this one.
	needed bool
	run    func(context.Context) (result, string, error)
}

// walk leads the operator through the steps of one service.
type walk struct {
	op       Operator
	in       installation
	getenv   func(string) string
	patience patience
	scrub    evidence.Redactor
	// directory is where files for the operator go.
	directory string

	service service
	// channel is where the commands came from, grant its access, and run the
	// run on show.
	channel, grant, run string
	// private and public are whether an answer for one person came to that
	// person alone, or to everybody because the service refused that.
	private, public bool
}

// through runs the steps and answers a line for each, those that never ran
// among them, and what ended the check early.
func (w *walk) through(ctx context.Context, steps []step) ([]line, error) {
	lines := make([]line, len(steps))
	for i, s := range steps {
		lines[i] = line{title: s.title, result: notRun}
	}
	for i, s := range steps {
		w.op.Say(fmt.Sprintf("Step %d of %d: %s", i+1, len(steps), s.title))
		var err error
		if lines[i].result, lines[i].note, err = s.run(ctx); err != nil {
			lines[i].result, lines[i].note = failed, "The check was ended during this step."
			return lines, err
		}
		w.op.Say("Result: " + string(lines[i].result) + ". " + lines[i].note)
		if s.needed && lines[i].result != passed {
			return lines, nil
		}
	}
	return lines, nil
}

// yes asks a question that only a person can answer.
func (w *walk) yes(ctx context.Context, question string) (bool, error) {
	n, err := w.choose(ctx, question, "yes", "no")
	return n == 0, err
}

// choose asks which of options is so, and takes its first letters.
func (w *walk) choose(ctx context.Context, question string, options ...string) (int, error) {
	for {
		said, err := w.op.Ask(ctx, question+" ["+strings.Join(options, "/")+"]")
		if err != nil {
			return 0, err //nolint:wrapcheck // the operator's own
		}
		if i := slices.IndexFunc(options, func(o string) bool { return said != "" && strings.HasPrefix(o, strings.ToLower(said)) }); i >= 0 {
			return i, nil
		}
	}
}

// until looks every moment whether check is so. When it is not for long, it
// asks whether to go on waiting. A look that fails counts as not so, and the
// operator is told of the last failure.
func (w *walk) until(ctx context.Context, what string, check func(context.Context) (bool, error)) (bool, error) {
	tick := time.NewTicker(w.patience.poll)
	defer tick.Stop()
	for {
		var last error
		for end := time.Now().Add(w.patience.limit); time.Now().Before(end); {
			ok, err := check(ctx)
			if ok && err == nil {
				return true, nil
			}
			last = err
			select {
			case <-ctx.Done():
				return false, context.Cause(ctx) //nolint:wrapcheck // the interrupt as it is
			case <-tick.C:
			}
		}
		w.tell(last)
		if more, err := w.yes(ctx, "infraweave has not seen "+what+" yet. Keep waiting?"); err != nil || !more {
			return false, err
		}
	}
}

// tell says what failed, without the credentials.
func (w *walk) tell(err error) {
	if err != nil {
		w.op.Say("infraweave said: " + w.scrub.Scrub(err.Error()))
	}
}

// api sends a request and says when it is refused.
func (w *walk) api(ctx context.Context, method, path string, in, out any) (bool, error) {
	err := w.in.Call(ctx, method, path, in, out)
	if err != nil && ctx.Err() != nil {
		return false, context.Cause(ctx) //nolint:wrapcheck // the interrupt as it is
	}
	w.tell(err)
	return err == nil, nil
}

// the notes of more than one step.
const (
	refusedByAPI = "infraweave's API refused the request."
	neverCame    = "infraweave did not see it."
	seenOnly     = "infraweave saw it, but the service did not show it as expected."
)

// asked waits for a request of the service after the first n.
func (w *walk) asked(ctx context.Context, n int, kind front.Kind, word string) (bool, error) {
	return w.until(ctx, "that request from "+w.service.name, func(context.Context) (bool, error) {
		for _, r := range w.in.Requests()[n:] {
			if r.Kind == kind && r.Word == word && r.Status == http.StatusOK {
				if kind == front.Command {
					w.channel = r.Channel
				}
				return true, nil
			}
		}
		return false, nil
	})
}

// does tells the operator what to do and waits for the request it makes.
func (w *walk) does(ctx context.Context, instruction string, kind front.Kind, word string) (bool, error) {
	n := len(w.in.Requests())
	w.op.Say(instruction)
	return w.asked(ctx, n, kind, word)
}

// sees ends a step whose last part only a person can see.
func (w *walk) sees(ctx context.Context, question string) (result, string, error) {
	ok, err := w.yes(ctx, question)
	if err != nil || !ok {
		return failed, seenOnly, err
	}
	return passed, "", nil
}

// ended is a step that a wait or a request ended early.
func ended(note string, err error) (result, string, error) { return failed, note, err }

// answered asks who saw an answer that was meant for the operator alone.
func (w *walk) answered(ctx context.Context, what string) (result, string, error) {
	n, err := w.choose(ctx, "Did "+what+" come as a message that only you can see, as one that the whole channel can see, or not at all?", "only", "channel", "none")
	switch {
	case err != nil:
		return failed, "", err //nolint:wrapcheck // the operator's own
	case n == 0:
		w.private = true
		return passed, "Only the person who asked can see it.", nil
	case n == 1:
		w.public = true
		return failed, "The whole channel can see it.", nil
	}
	return failed, seenOnly, nil
}

func (w *walk) say(command string) string {
	return fmt.Sprintf("send this in the channel:\n\n    %s %s", w.service.mention, command)
}

// follows is whether the stack's runs are shown in a channel.
func (w *walk) follows(ctx context.Context) (bool, error) {
	var s api.Stack
	if err := w.in.Call(ctx, http.MethodGet, "/stacks/"+workbench.Stack, nil, &s); err != nil {
		return false, err //nolint:wrapcheck // names the request
	}
	return w.service.follows(s), nil
}

// may gives the channel access to the stack's space.
func (w *walk) may(ctx context.Context, level string) (bool, error) {
	in := map[string]any{"accessRules": []map[string]string{{"space": workbench.Space, "spaceAccessLevel": level}}}
	if w.grant != "" {
		return w.api(ctx, http.MethodPatch, "/managed-user-group-integrations/"+w.grant, in, nil)
	}
	in["integrationName"], in["integrationType"], in[w.service.channelField] = workbench.Stack, w.service.kind, w.channel
	var made struct {
		ID string `json:"id"`
	}
	ok, err := w.api(ctx, http.MethodPost, "/managed-user-group-integrations", in, &made)
	w.grant = made.ID
	return ok, err
}

// trigger starts a tracked run and waits until it waits for confirmation.
func (w *walk) trigger(ctx context.Context) (bool, error) {
	var run api.Run
	if ok, err := w.api(ctx, http.MethodPost, "/stacks/"+workbench.Stack+"/runs", map[string]string{"runType": "TRACKED"}, &run); err != nil || !ok {
		return false, err
	}
	w.run = run.Id
	w.op.Say("A run has started. Watch the channel while infraweave plans it.")
	return w.reaches(ctx, "UNCONFIRMED")
}

// reaches waits until the run has been in state.
func (w *walk) reaches(ctx context.Context, state api.RunState) (bool, error) {
	return w.until(ctx, "the run become "+string(state), func(ctx context.Context) (bool, error) {
		n, err := w.times(ctx, state)
		return n > 0, err
	})
}

// times is how often the run came into state.
func (w *walk) times(ctx context.Context, state api.RunState) (n int, err error) {
	var run api.Run
	if err := w.in.Call(ctx, http.MethodGet, "/runs/"+w.run, nil, &run); err != nil {
		return 0, err //nolint:wrapcheck // names the request
	}
	for _, t := range run.History {
		if t.State == state {
			n++
		}
	}
	return n, nil
}

// credential is a value of the service's app, from the environment or the
// operator. again asks the operator whatever the environment holds.
func (w *walk) credential(ctx context.Context, name, env string, secret, again bool) (string, error) {
	value := strings.TrimSpace(w.getenv(env))
	if value == "" || again {
		ask := w.op.Ask
		if secret {
			ask = w.op.Secret
		}
		var err error
		if value, err = ask(ctx, name); err != nil {
			return "", err //nolint:wrapcheck // the operator's own
		}
	} else {
		w.op.Say(name + ": taken from " + env)
	}
	if secret && value != "" {
		w.scrub.Secret(value, "[redacted]")
	}
	return value, nil
}

// enters sends what values answers until infraweave takes it, three times at
// most.
func (w *walk) enters(ctx context.Context, path string, values func(again bool) (any, error)) (result, string, error) {
	for try := range 3 {
		in, err := values(try > 0)
		if err != nil {
			return failed, "", err
		}
		if ok, err := w.api(ctx, http.MethodPost, path, in, nil); ok || err != nil {
			return passed, "", err
		}
	}
	return failed, refusedByAPI, nil
}

// connected is whether the service is connected.
func (w *walk) connected(ctx context.Context) (bool, error) {
	err := w.in.Call(ctx, http.MethodGet, w.service.path, nil, nil)
	if errors.As(err, &sdk.NotFound{}) {
		return false, nil
	}
	return err == nil, err //nolint:wrapcheck // names the request
}
