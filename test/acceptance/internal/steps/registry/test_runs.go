package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// testRunSteps read the test runs of a module version and the runs a
// module's run reads answer.
type testRunSteps struct{ w *harness.World }

func (s *testRunSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^the answer's id is not the version "(\w+)"$`, s.notVersion)
	sc.Step(`^the answer's runs name (\d+) runs?$`, s.runCount)
	sc.Step(`^the answer is the TESTING runs titled "([^"]*)", the first kept as "(\w+)"$`, s.testingRuns)
	sc.Step(`^token "(\w+)" eventually reads the version "(\w+)" of "([^"]+)" naming (\d+) runs? through ([AB])$`, s.eventuallyRuns)
	sc.Step(`^the answer's run (\d+) is kept as "(\w+)"$`, s.keepRun)
	sc.Step(`^token "(\w+)" eventually reads the run "(\w+)" of the module "([^"]+)" as "([A-Z_]+)" through ([AB])$`, s.eventually)
	sc.Step(`^token "(\w+)" eventually reads the run "(\w+)" of the module "([^"]+)" needing an approval through ([AB])$`, s.eventuallyNeedsApproval)
	sc.Step(`^the answer's policy receipts name the policies "([^"]*)"$`, s.receipts)
	sc.Step(`^the answer's run history is "([^"]*)"$`, s.history)
	sc.Step(`^the answer's run history ends "([^"]*)"$`, s.historyEnds)
	sc.Step(`^the run "(\w+)" is the run "(\w+)"$`, s.same)
	sc.Step(`^the answer's run history never names "([A-Z_]+)"$`, s.historyLacks)
	sc.Step(`^the answer lists the runs "([^"]*)"$`, s.listsRuns)
	sc.Step(`^the creation second of the run "(\w+)" is kept as "(\w+)"$`, s.keepCreated)
}

// body is the last answer as a JSON object.
func (s *testRunSteps) body() (map[string]any, error) {
	r := s.w.Last()
	var out map[string]any
	if err := json.Unmarshal(r.Body, &out); err != nil {
		return nil, fmt.Errorf("%w: not an object: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	return out, nil
}

// notVersion checks that the answered version is another than {name}.
func (s *testRunSteps) notVersion(name string) error {
	b, err := s.body()
	if err != nil {
		return err
	}
	if b["id"] == s.w.IDs[name] {
		return fmt.Errorf("%w: the answer is the version %s itself", harness.ErrStep, name)
	}
	return nil
}

// runs are the IDs the answered version's runs name.
func (s *testRunSteps) runs() ([]string, error) {
	b, err := s.body()
	if err != nil {
		return nil, err
	}
	list, ok := b["runs"].([]any)
	if !ok {
		return nil, fmt.Errorf("%w: the answer has no runs: %v", harness.ErrStep, b)
	}
	out := make([]string, 0, len(list))
	for _, r := range list {
		ref, _ := r.(map[string]any)
		id, _ := ref["id"].(string)
		out = append(out, id)
	}
	return out, nil
}

func (s *testRunSteps) runCount(n int) error {
	got, err := s.runs()
	if err != nil {
		return err
	}
	if len(got) != n {
		return fmt.Errorf("%w: the version names %d runs %v, want %d", harness.ErrStep, len(got), got, n)
	}
	return nil
}

// eventuallyRuns reads the version until it names n runs, which it
// starts once its archive is built.
func (s *testRunSteps) eventuallyRuns(ctx context.Context, token, name, module string, n int, replica string) error {
	target := "/api/v1/modules/" + module + "/version?id=" + s.w.IDs[name]
	return deps.Eventually(ctx, "version "+name+" to name "+strconv.Itoa(n)+" runs", func(ctx context.Context) (bool, error) {
		r, err := s.w.Do(ctx, replica, token, http.MethodGet, target, nil)
		if err != nil {
			return false, err //nolint:wrapcheck // the harness names the request
		}
		got, err := s.runs()
		return r.Status == http.StatusOK && err == nil && len(got) == n, nil
	})
}

// eventuallyNeedsApproval reads the module's run until its approval
// policies have held it, which they decide once it is scheduled.
func (s *testRunSteps) eventuallyNeedsApproval(ctx context.Context, token, run, module, replica string) error {
	target := "/api/v1/modules/" + module + "/run?id=" + s.w.IDs[run]
	return deps.Eventually(ctx, "run "+run+" to need an approval", func(ctx context.Context) (bool, error) {
		r, err := s.w.Do(ctx, replica, token, http.MethodGet, target, nil)
		if err != nil {
			return false, err //nolint:wrapcheck // the harness names the request
		}
		b, err := s.body()
		return r.Status == http.StatusOK && err == nil && b["needsApproval"] == true, nil
	})
}

// receipts checks the names of the policies whose receipts the answered
// run holds.
func (s *testRunSteps) receipts(want string) error {
	b, err := s.body()
	if err != nil {
		return err
	}
	list, _ := b["policyReceipts"].([]any)
	names := make([]string, 0, len(list))
	for _, r := range list {
		receipt, _ := r.(map[string]any)
		name, _ := receipt["policyName"].(string)
		names = append(names, name)
	}
	if got := strings.Join(names, ", "); got != want {
		return fmt.Errorf("%w: the receipts name %q, want %q", harness.ErrStep, got, want)
	}
	return nil
}

// keepRun keeps the answered version's run at index i, from 1, as {name}.
func (s *testRunSteps) keepRun(i int, name string) error {
	got, err := s.runs()
	if err != nil {
		return err
	}
	if i < 1 || i > len(got) {
		return fmt.Errorf("%w: the version names %d runs, none at %d", harness.ErrStep, len(got), i)
	}
	s.w.IDs[name] = got[i-1]
	return nil
}

// eventually reads the module's run until it is in state, for at most
// the harness's patience with a worker.
func (s *testRunSteps) eventually(ctx context.Context, token, run, module, state, replica string) error {
	deadline := time.Now().Add(10 * time.Minute)
	target := "/api/v1/modules/" + module + "/run?id=" + s.w.IDs[run]
	for {
		r, err := s.w.Do(ctx, replica, token, http.MethodGet, target, nil)
		if err != nil && r.Status == 0 {
			return err //nolint:wrapcheck // the harness names the request
		}
		var b struct {
			State string `json:"state"`
		}
		_ = json.Unmarshal(r.Body, &b)
		if b.State == state {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%w: the run %s is %s, want %s: %d %s", harness.ErrStep, run, b.State, state, r.Status, r.Body)
		}
		select {
		case <-ctx.Done():
			return ctx.Err() //nolint:wrapcheck // the scenario's end
		case <-time.After(500 * time.Millisecond):
		}
	}
}

// history checks the states the answered run passed through, oldest
// first, comma-separated.
func (s *testRunSteps) history(want string) error {
	got, err := s.states()
	if err != nil {
		return err
	}
	if got != want {
		return fmt.Errorf("%w: the run's history is %s, want %s", harness.ErrStep, got, want)
	}
	return nil
}

// same checks that the runs kept as a and b are one run.
func (s *testRunSteps) same(a, b string) error {
	if s.w.IDs[a] == "" || s.w.IDs[a] != s.w.IDs[b] {
		return fmt.Errorf("%w: the run %s is %q, not the run %s, %q", harness.ErrStep, a, s.w.IDs[a], b, s.w.IDs[b])
	}
	return nil
}

// historyEnds checks the last states the answered run passed through.
func (s *testRunSteps) historyEnds(want string) error {
	got, err := s.states()
	if err != nil {
		return err
	}
	if got != want && !strings.HasSuffix(got, ","+want) {
		return fmt.Errorf("%w: the run's history is %s, want it to end %s", harness.ErrStep, got, want)
	}
	return nil
}

// historyLacks checks that the answered run never passed through state.
func (s *testRunSteps) historyLacks(state string) error {
	got, err := s.states()
	if err != nil {
		return err
	}
	if slices.Contains(strings.Split(got, ","), state) {
		return fmt.Errorf("%w: the run's history %s names %s", harness.ErrStep, got, state)
	}
	return nil
}

// states are the states of the answered run's history, oldest first,
// comma-separated.
func (s *testRunSteps) states() (string, error) {
	r := s.w.Last()
	var b struct {
		History []struct {
			State string `json:"state"`
		} `json:"history"`
	}
	if err := json.Unmarshal(r.Body, &b); err != nil {
		return "", fmt.Errorf("%w: not a run: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	got := make([]string, len(b.History))
	for i, h := range b.History {
		got[i] = h.State
	}
	return strings.Join(got, ","), nil
}

// listsRuns checks the IDs of the answered page of runs, in its order,
// each {name} resolved.
func (s *testRunSteps) listsRuns(want string) error {
	r := s.w.Last()
	var b struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	if err := json.Unmarshal(r.Body, &b); err != nil {
		return fmt.Errorf("%w: not a page of runs: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	got := make([]string, len(b.Items))
	for i, it := range b.Items {
		got[i] = it.ID
	}
	var ids []string
	for n := range strings.SplitSeq(want, ",") {
		if n = strings.TrimSpace(n); n != "" {
			ids = append(ids, s.w.IDs[n])
		}
	}
	if !slices.Equal(got, ids) {
		return fmt.Errorf("%w: the page lists %v, want %v (%s)", harness.ErrStep, got, ids, want)
	}
	return nil
}

// keepCreated keeps the last answered run's createdAt, a Unix second, as
// {name}, with {name}+1 the second after it.
func (s *testRunSteps) keepCreated(run, name string) error {
	r := s.w.Last()
	var b struct {
		ID        string `json:"id"`
		CreatedAt int64  `json:"createdAt"`
	}
	if err := json.Unmarshal(r.Body, &b); err != nil || b.ID != s.w.IDs[run] {
		return fmt.Errorf("%w: the answer is not the run %s: %d %s", harness.ErrStep, run, r.Status, r.Body)
	}
	s.w.IDs[name] = strconv.FormatInt(b.CreatedAt, 10)
	s.w.IDs[name+"_before"] = strconv.FormatInt(b.CreatedAt-1, 10)
	s.w.IDs[name+"_after"] = strconv.FormatInt(b.CreatedAt+1, 10)
	return nil
}

// testingRuns checks that the last answer is a list of TESTING runs whose
// titles are want's, comma-separated, in order, and keeps the first's ID
// as name.
func (s *testRunSteps) testingRuns(want, name string) error {
	r := s.w.Last()
	var runs []struct {
		ID    string `json:"id"`
		Type  string `json:"type"`
		Title string `json:"title"`
	}
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &runs) != nil || len(runs) == 0 {
		return fmt.Errorf("%w: not a list of runs: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	titles := make([]string, len(runs))
	for i, run := range runs {
		if run.Type != "TESTING" {
			return fmt.Errorf("%w: run %s is %s, want TESTING", harness.ErrStep, run.ID, run.Type)
		}
		titles[i] = run.Title
	}
	if got := strings.Join(titles, ","); got != want {
		return fmt.Errorf("%w: the runs are titled %q, want %q", harness.ErrStep, got, want)
	}
	s.w.IDs[name] = runs[0].ID
	return nil
}
