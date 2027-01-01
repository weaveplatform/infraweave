package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/pkg/sdk"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// answerSteps are the steps every area's scenarios send requests and
// check answers with: a request sent through either server by the
// browser or with a named token, with a body of a given size or under a
// declared Content-Type, and the last answer's status, problem and members.
type answerSteps struct {
	w       *harness.World
	started time.Time
}

func (a *answerSteps) register(sc *godog.ScenarioContext) {
	a.started = time.Now()
	sc.Step(
		`^(the browser|token "\w+") sends "([A-Z]+) ([^"]+)"(?: with '([^']*)')? through ([AB])$`,
		a.w.SendAs,
	)
	sc.Step(`^token "(\w+)" sends "([A-Z]+) ([^"]+)" with a body of (\d+) bytes through ([AB])$`,
		a.sized)
	sc.Step(`^token "(\w+)" sends "([A-Z]+) ([^"]+)" with the body '([^']*)' as "([^"]+)" through ([AB])$`,
		a.typed)
	sc.Step(`^it answers (\d+)$`, a.answers)
	sc.Step(`^it answers a (\d+) problem "([a-z-]+)"$`, a.answersProblem)
	sc.Step(`^the answer's ([\w.]+) is '([^']*)'$`, a.member)
	sc.Step(`^the answer's ([\w.]+) is a time within the scenario's run$`, a.recent)
	sc.Step(`^the answer leaves out "([^"]+)"$`, a.leavesOut)
}

// sized sends a JSON object of exactly size bytes, whose one member no
// schema names, with the named token.
func (a *answerSteps) sized(ctx context.Context, name, method, path string, size int, replica string) error {
	const frame = len(`{"x":""}`)
	if size < frame {
		return fmt.Errorf("%w: a body of %d bytes is under %d", harness.ErrStep, size, frame)
	}
	body := json.RawMessage(`{"x":"` + strings.Repeat("x", size-frame) + `"}`)
	r, err := a.w.Do(ctx, replica, name, method, a.w.Resolve(path), body)
	if err != nil && r.Status == 0 {
		return err
	}
	return nil
}

// typed sends body, with each {name} resolved, with the named token,
// declaring contentType in place of the media the client would choose.
func (a *answerSteps) typed(ctx context.Context, name, method, path, body, contentType, replica string) error {
	r, err := a.w.Do(ctx, replica, name, method, a.w.Resolve(path), json.RawMessage(a.w.Resolve(body)),
		sdk.Header{Name: "Content-Type", Value: contentType})
	if err != nil && r.Status == 0 {
		return err
	}
	return nil
}

func (a *answerSteps) answers(code int) error {
	r := a.w.Last()
	if r.Status != code {
		return fmt.Errorf("%w: answered %d, want %d: %s", harness.ErrStep, r.Status, code, r.Body)
	}
	return nil
}

func (a *answerSteps) answersProblem(code, slug string) error {
	return harness.IsProblem(a.w.Last(), "the request", code, slug)
}

// member checks the last answer's member name, a dotted path of object
// members and list positions, against want as JSON, with each {name} resolved.
func (a *answerSteps) member(name, want string) error {
	var w any
	r := a.w.Last()
	g, err := read(r.Body, name)
	if err != nil || json.Unmarshal([]byte(a.w.Resolve(want)), &w) != nil || !reflect.DeepEqual(g, w) {
		return fmt.Errorf("%w: %s is not %s: %d %s", harness.ErrStep, name, want, r.Status, r.Body)
	}
	return nil
}

// read is the member of the JSON body at name, a path of keys and list
// positions joined by points; nil when there is none.
func read(body []byte, name string) (any, error) {
	var g any
	if err := json.Unmarshal(body, &g); err != nil {
		return nil, fmt.Errorf("the answer: %w", err)
	}
	for key := range strings.SplitSeq(name, ".") {
		if list, ok := g.([]any); ok {
			if i, err := strconv.Atoi(key); err == nil && i >= 0 && i < len(list) {
				g = list[i]
				continue
			}
		}
		obj, _ := g.(map[string]any)
		g = obj[key]
	}
	return g, nil
}

// recent checks that the last answer's member name is a Unix time between
// the scenario's start and now.
func (a *answerSteps) recent(name string) error {
	r := a.w.Last()
	g, _ := read(r.Body, name)
	got, ok := g.(float64)
	if !ok {
		return fmt.Errorf("%w: %s is no time: %d %s", harness.ErrStep, name, r.Status, r.Body)
	}
	if now := time.Now().Unix(); int64(got) < a.started.Unix() || int64(got) > now {
		return fmt.Errorf("%w: %s %v is outside the scenario's run, %d to %d", harness.ErrStep, name, got,
			a.started.Unix(), now)
	}
	return nil
}

// leavesOut checks that the last answer names nothing of text, such as
// another organization's account.
func (a *answerSteps) leavesOut(text string) error {
	r := a.w.Last()
	if r.Status != http.StatusOK || strings.Contains(string(r.Body), text) {
		return fmt.Errorf("%w: the answer names %q: %d %s", harness.ErrStep, text, r.Status, r.Body)
	}
	return nil
}
