package chat

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/chat/front"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/pkg/sdk"
)

type object = map[string]any

// What must reach no result file.
const (
	secretValue = "s3cret-value"
	channelID   = "C0SECRETCHANNEL"
	personName  = "U0GRACE (grace)"
)

var errAPI = errors.New("refused because of " + secretValue)

// stage is an installation, its service and the operator in one: what the
// operator is told to do happens at once.
type stage struct {
	// refuse holds the requests the API refuses, as "POST /policies", and
	// ignore what the operator is told and does not do.
	refuse, ignore string
	// answers are the operator's by a part of the question. Any other
	// question is answered yes.
	answers map[string]string
	// sameState keeps the run as it is when it is confirmed or discarded.
	sameState, anonymous, twice bool

	// service is what a run's history calls the service.
	service            string
	connected, follows bool
	level              string
	runs               int
	history            []string
	requests           []front.Request
	held               time.Duration
	said               []string
}

func (s *stage) Requests() []front.Request { return s.requests }
func (s *stage) Hold(d time.Duration)      { s.held = d }

func (s *stage) Call(_ context.Context, method, path string, in, out any) error {
	what := method + " " + path
	if s.refuse != "" && strings.HasPrefix(what, s.refuse) {
		if strings.HasSuffix(path, "/set") {
			return errAPI
		}
		return errors.New("refused")
	}
	var answer any
	switch {
	case what == "GET /slack-integration" || what == "GET /teams-integration":
		if !s.connected {
			return sdk.NotFound{}
		}
	case what == "GET /slack-app-manifest":
		answer = "{}"
	case what == "POST /slack-integration/oauth/redirect":
		answer = object{"providerUrl": "https://slack.example.com/authorize"}
	case what == "GET /teams-app-package":
		*out.(*[]byte) = []byte("zip")
		return nil
	case strings.Contains(path, "/managed-user-group-integrations"):
		raw, _ := json.Marshal(in)
		s.level = map[bool]string{true: "WRITE", false: "READ"}[strings.Contains(string(raw), "WRITE")]
		answer = object{"id": "grant"}
	case what == "GET /stacks/chat-check":
		answer = object{"integrations": object{"slack": object{"activated": s.follows}, "teams": object{"activated": s.follows}}}
	case what == "POST /stacks/chat-check/runs":
		s.runs++
		s.history = []string{"QUEUED", "UNCONFIRMED"}
		answer = object{"id": "run"}
	case what == "GET /runs/run":
		var history []object
		for _, state := range s.history {
			one := object{"state": state}
			if !s.anonymous {
				one["username"] = s.service + " user " + personName
			}
			history = append(history, one)
		}
		answer = object{"id": "run", "history": history}
	}
	if out == nil || answer == nil {
		return nil
	}
	raw, err := json.Marshal(answer)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func (s *stage) press(verb string, states ...string) {
	s.requests = append(s.requests, front.Request{Kind: front.Press, Word: verb, Status: http.StatusOK})
	if s.twice {
		s.requests = append(s.requests, s.requests[len(s.requests)-1])
	}
	if !s.sameState {
		s.history = append(s.history, states...)
	}
}

func (s *stage) Say(text string) {
	s.said = append(s.said, text)
	if s.ignore != "" && strings.Contains(text, s.ignore) {
		return
	}
	command := func(word string) {
		s.requests = append(s.requests, front.Request{Kind: front.Command, Word: word, Channel: channelID, Status: http.StatusOK})
	}
	switch {
	case strings.Contains(text, "infraweave subscribe chat-check"):
		command("subscribe")
		s.follows = s.level != ""
	case strings.Contains(text, "infraweave unsubscribe chat-check"):
		s.follows = false
	case strings.Contains(text, "infraweave help"):
		command("help")
	case strings.Contains(text, "beside the Request URL"):
		s.requests = append(s.requests, front.Request{Kind: front.Verification, Status: http.StatusOK})
	case strings.Contains(text, "open this address"), strings.Contains(text, "Upload a custom app"):
		s.connected = true
	case strings.Contains(text, "choose Show planned changes"):
		s.press(showChanges)
	case strings.Contains(text, "choose Hide planned changes"):
		s.press(hideChanges)
	case strings.Contains(text, "choose Confirm. infraweave must refuse"):
		s.press(confirm)
	case strings.Contains(text, "choose Confirm again"):
		s.press(confirm, "CONFIRMED", "FINISHED")
	case strings.Contains(text, "choose Discard"):
		s.press(discard, "DISCARDED")
	case strings.Contains(text, "Remove the app from the"):
		s.connected = false
	}
}

func (s *stage) Ask(_ context.Context, question string) (string, error) {
	for part, answer := range s.answers {
		if strings.Contains(question, part) {
			if answer == "" {
				return "", errors.New("the terminal is gone")
			}
			return answer, nil
		}
	}
	switch {
	case strings.Contains(question, "Keep waiting?"), strings.Contains(question, "GCC"):
		return "no", nil
	case strings.Contains(question, "[only/channel/none]"):
		return "only", nil
	case strings.Contains(question, "/no]"):
		return "Y", nil
	}
	return "typed", nil
}

func (s *stage) Secret(context.Context, string) (string, error) { return secretValue, nil }

// checked is what a check of the service on the stage writes.
func checked(t *testing.T, name string, s *stage, getenv func(string) string) (string, error) {
	t.Helper()
	dir := t.TempDir()
	var err error
	s.service = strings.ToUpper(name[:1]) + name[1:]
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancelCause(t.Context())
		defer cancel(nil)
		w := &walk{op: s, in: s, getenv: getenv, patience: usual, directory: dir, service: services[name]}
		err = w.check(ctx, "abc123", dir, time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC))
	})
	file := strings.ReplaceAll(strings.ToLower(services[name].name), " ", "-") + "-20261229T120000Z.md"
	raw, readErr := repofiles.Read(t, dir+"/"+file)
	if readErr != nil {
		t.Fatal(readErr)
	}
	for _, private := range append([]string{secretValue, channelID, "U0GRACE", "typed", dir}, "example.com") {
		if strings.Contains(string(raw), private) {
			t.Errorf("the result names %s:\n%s", private, raw)
		}
	}
	if strings.Contains(strings.Join(s.said, "\n"), secretValue) || err != nil && strings.Contains(err.Error(), secretValue) {
		t.Error("the secret was shown")
	}
	return string(raw), err
}

func none(string) string { return "" }

func TestUnitEveryStepPasses(t *testing.T) {
	for name, want := range map[string]string{"slack": "12 passed, 0 failed, 0 not seen, 0 not run", "teams": "14 passed, 0 failed, 1 not seen, 0 not run"} {
		t.Run(name, func(t *testing.T) {
			s := &stage{answers: map[string]string{}}
			got, err := checked(t, name, s, none)
			if err != nil || !strings.Contains(got, want) || !strings.Contains(got, "- Commit: abc123\n- Date: 2026-12-29\n") {
				t.Errorf("%v:\n%s", err, got)
			}
			if name == "teams" && (s.held != slow || s.runs != 3) {
				t.Errorf("held %s, started %d runs", s.held, s.runs)
			}
		})
	}
}

func TestUnitAStepThatFailsSaysWhy(t *testing.T) {
	for name, c := range map[string]struct {
		service string
		stage   stage
		want    string
	}{
		"no manifest":              {"slack", stage{refuse: "GET /slack-app-manifest"}, "| An app is made from infraweave's manifest | failed | " + refusedByAPI},
		"manifest refused":         {"slack", stage{answers: object2("Did Slack create", "no")}, "manifest | failed | " + seenOnly},
		"credentials refused":      {"slack", stage{refuse: "POST /slack-app-config/set"}, "credentials | failed | " + refusedByAPI},
		"not verified":             {"slack", stage{ignore: "beside the Request URL"}, "address | failed | " + neverCame},
		"no redirect":              {"slack", stage{refuse: "POST /slack-integration"}, "accepts the app | failed | " + refusedByAPI},
		"not accepted":             {"slack", stage{ignore: "open this address"}, "accepts the app | failed | " + neverCame},
		"connection not told":      {"slack", stage{refuse: "GET /slack-integration"}, "accepts the app | failed | " + neverCame},
		"no command":               {"slack", stage{ignore: "Choose a public channel"}, "without access is refused | failed | " + neverCame},
		"refusal for all in Slack": {"slack", stage{answers: object2("not allowed to read", "channel")}, "without access is refused | failed | The whole channel can see it."},
		"refusal for all in Teams": {"teams", stage{answers: object2("not allowed to read", "channel")}, "without access is refused | passed | The whole channel can see it."},
		"refusal for nobody":       {"slack", stage{answers: object2("not allowed to read", "none")}, "without access is refused | failed | " + seenOnly},
		"follows without access":   {"slack", stage{level: "READ"}, "without access is refused | failed | The channel follows the stack without access."},
		"stack not told":           {"slack", stage{refuse: "GET /stacks/"}, "without access is refused | failed | " + refusedByAPI},
		"no access":                {"slack", stage{refuse: "POST /managed"}, "follows the stack | failed | " + refusedByAPI},
		"does not follow":          {"slack", stage{ignore: "The channel may now read"}, "follows the stack | failed | " + neverCame},
		"no run":                   {"slack", stage{refuse: "POST /stacks/"}, "changes in place | failed | The run did not come to wait"},
		"run not told":             {"slack", stage{refuse: "GET /runs/"}, "changes in place | failed | The run did not come to wait"},
		"changes not shown":        {"slack", stage{ignore: "choose Show"}, "shown and hidden | failed | " + neverCame},
		"changes not seen":         {"slack", stage{answers: object2("terraform_data.check", "no")}, "shown and hidden | failed | " + seenOnly},
		"changes not hidden":       {"slack", stage{ignore: "choose Hide"}, "shown and hidden | failed | " + neverCame},
		"no confirm":               {"slack", stage{ignore: "infraweave must refuse"}, "Confirm is refused | failed | " + neverCame},
		"refused confirm not seen": {"slack", stage{answers: object2("not allowed to write", "no")}, "Confirm is refused | failed | " + seenOnly},
		"no write access":          {"slack", stage{refuse: "PATCH /managed"}, "applies the run | failed | " + refusedByAPI},
		"not applied":              {"slack", stage{sameState: true}, "applies the run | failed | The run did not finish."},
		"nobody confirmed":         {"slack", stage{anonymous: true}, "applies the run | failed | The run's history"},
		"still follows":            {"slack", stage{ignore: "infraweave unsubscribe"}, "stops following the stack | failed | " + neverCame},
		"not removed":              {"slack", stage{ignore: "Remove the app from the"}, "disconnects infraweave | failed | " + neverCame},
		"no endpoint":              {"teams", stage{refuse: "GET /teams-app-config"}, "registered in Azure | failed | " + refusedByAPI},
		"no package":               {"teams", stage{refuse: "GET /teams-app-package"}, "connects the team | failed | " + refusedByAPI},
		"no reply":                 {"teams", stage{ignore: "infraweave help"}, "thread is private | failed | " + neverCame},
		"reply for all":            {"teams", stage{answers: object2("the list of commands", "channel")}, "a reply takes its place | passed | An answer for one person came"},
		"no answer for one":        {"teams", stage{answers: object2("[only/channel/none]", "none")}, "refused | failed | " + seenOnly},
		"no policy":                {"teams", stage{refuse: "POST /policies"}, "thread changes in place | failed | " + refusedByAPI},
		"no discard by the API":    {"teams", stage{refuse: "POST /stacks/chat-check/runs/discard"}, "thread changes in place | failed | " + refusedByAPI},
		"no slow press":            {"teams", stage{ignore: "choose Discard"}, "counts once | failed | " + neverCame},
		"slow press ignored":       {"teams", stage{sameState: true}, "counts once | failed | The run was not discarded."},
		"nobody discarded":         {"teams", stage{anonymous: true}, "counts once | failed | The run was not discarded once"},
		"pressed again":            {"teams", stage{twice: true}, "counts once | passed | Teams sent the press more than once."},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := checked(t, c.service, &c.stage, none)
			if !strings.Contains(got, c.want) {
				t.Errorf("%q is not in, %v:\n%s", c.want, err, got)
			}
			if strings.Contains(got, "| failed |") != errors.Is(err, ErrFailed) {
				t.Errorf("the check ended with %v:\n%s", err, got)
			}
		})
	}
}

func object2(part, answer string) map[string]string { return map[string]string{part: answer} }

// TestUnitATerminalThatIsGoneEndsTheCheckAtOnce takes each question away in
// turn.
func TestUnitATerminalThatIsGoneEndsTheCheckAtOnce(t *testing.T) {
	for service, questions := range map[string][]string{
		"slack": {
			"Did Slack create", "Client ID", "Verified?", "not allowed to read", `Does the channel show`, "exactly one message", "terraform_data.check", "Is the list gone",
			"not allowed to write", "now say FINISHED",
		},
		"teams": {"Did Azure take", "App Tenant ID", "GCC", "the list of commands", "Two runs have started", "now say DISCARDED"},
	} {
		for _, q := range questions {
			t.Run(q, func(t *testing.T) {
				got, err := checked(t, service, &stage{answers: object2(q, "")}, none)
				if err == nil || errors.Is(err, ErrFailed) || !strings.Contains(got, "| failed | The check was ended during this step. |") {
					t.Errorf("%v:\n%s", err, got)
				}
			})
		}
	}
	for _, ignored := range []string{"beside the Request URL", "open this address", "Choose a public", "The channel may now read", "choose Show", "choose Hide", "must refuse", "infraweave unsubscribe", "Remove the app from the"} {
		t.Run(ignored, func(t *testing.T) {
			if got, err := checked(t, "slack", &stage{ignore: ignored, answers: object2("Keep waiting?", "")}, none); err == nil || errors.Is(err, ErrFailed) {
				t.Errorf("%v:\n%s", err, got)
			}
		})
	}
}

func TestUnitCredentialsComeFromTheEnvironmentOnce(t *testing.T) {
	asked := 0
	s := &stage{refuse: "POST /slack-app-config/set"}
	_, err := checked(t, "slack", s, func(name string) string {
		if !strings.HasPrefix(name, "LAB_SLACK_") {
			t.Errorf("%s was read", name)
		}
		asked++
		return secretValue
	})
	if !errors.Is(err, ErrFailed) || asked != 9 || strings.Count(strings.Join(s.said, "\n"), "taken from LAB_SLACK_CLIENT_SECRET") != 1 {
		t.Errorf("%v; read %d variables; said %q", err, asked, s.said)
	}
}

func TestUnitAnInterruptEndsAWaitAndIsInTheResult(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		s := &stage{ignore: "beside the Request URL"}
		w := &walk{op: s, in: s, getenv: none, patience: usual, directory: t.TempDir(), service: services["slack"]}
		time.AfterFunc(time.Minute, cancel)
		lines, err := w.through(ctx, w.steps())
		if !errors.Is(err, context.Canceled) || lines[2].result != failed || lines[3].result != notRun {
			t.Errorf("%v: %+v", err, lines)
		}
		s.refuse = "GET"
		if ok, err := w.api(ctx, http.MethodGet, "/x", nil, nil); ok || !errors.Is(err, context.Canceled) {
			t.Errorf("a request after the interrupt = %t, %v", ok, err)
		}
		w.run, s.history, s.ignore, s.refuse = "run", nil, "", ""
		if _, _, err := w.slowPress(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("a slow press after the interrupt = %v", err)
		}
	})
}

func TestUnitWaitingLongerIsTheOperatorsChoice(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := &stage{answers: object2("Keep waiting?", "yes")}
		w := &walk{op: s, patience: usual, service: services["slack"]}
		start := time.Now()
		ok, err := w.until(t.Context(), "it", func(context.Context) (bool, error) { return time.Since(start) > 2*usual.limit, nil })
		if waited := time.Since(start); !ok || err != nil || waited > 3*usual.limit {
			t.Errorf("until = %t, %v after %s", ok, err, waited)
		}
	})
}

func TestUnitAResultThatCannotBeWrittenIsAnError(t *testing.T) {
	path, err := report{service: "Slack"}.write(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (report{service: "Slack"}).write(path); err == nil {
		t.Error("a file was taken as the directory")
	}
	w := &walk{op: &stage{answers: object2("Did Slack create", "no")}, in: &stage{}, getenv: none, patience: usual, directory: path, service: services["slack"]}
	if err := w.check(t.Context(), "", path, time.Now()); err == nil || errors.Is(err, ErrFailed) {
		t.Errorf("check = %v", err)
	}
	for _, step := range []func(context.Context) (result, string, error){w.slackApp, w.teamsConnect} {
		if how, _, err := step(t.Context()); how != failed || err == nil {
			t.Errorf("a step without a directory = %s, %v", how, err)
		}
	}
}
