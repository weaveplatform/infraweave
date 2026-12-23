package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// proposedChangeSteps read the test runs a module's proposed changes start
// and the pull requests a module lists.
type proposedChangeSteps struct{ w *harness.World }

func (s *proposedChangeSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^token "(\w+)" eventually lists the TESTING runs titled "([^"]*)" of the module "([^"]+)" at the commit "(\w+)" on "([^"]+)", `+
		`the first kept as "(\w+)"(?: and the second as "(\w+)")?, through ([AB])$`, s.eventually)
	sc.Step(`^token "(\w+)" lists (\d+) TESTING runs? of the module "([^"]+)" through ([AB])$`, s.count)
	sc.Step(`^token "(\w+)" eventually lists the pull requests "([^"]*)" of the module "([^"]+)" with the runs "([^"]*)" through ([AB])$`, s.requests)
}

// testRun is what the steps read of a module's test run.
type testRun struct {
	ID          string  `json:"id"`
	Type        string  `json:"type"`
	Title       string  `json:"title"`
	Branch      string  `json:"branch"`
	TriggeredBy *string `json:"triggeredBy"`
	Commit      struct {
		Hash string `json:"hash"`
	} `json:"commit"`
}

// tests reads the module's TESTING runs of the last days, newest first.
func (s *proposedChangeSteps) tests(ctx context.Context, token, module, replica string) ([]testRun, error) {
	now := time.Now()
	target := fmt.Sprintf("/api/v1/modules/%s/runs-in-range?start=%d&end=%d&limit=100", module, now.Add(-24*time.Hour).Unix(), now.Add(time.Hour).Unix())
	r, err := s.w.Do(ctx, replica, token, http.MethodGet, target, nil)
	if err != nil {
		return nil, err //nolint:wrapcheck // the harness names the request
	}
	var page struct {
		Items []testRun `json:"items"`
	}
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &page) != nil {
		return nil, fmt.Errorf("%w: not a page of runs: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	return slices.DeleteFunc(page.Items, func(t testRun) bool { return t.Type != "TESTING" }), nil
}

// eventually waits for the module's test runs on branch at the commit to be
// those titled titles, newest first, each triggered by nobody.
// It keeps the first as name and, unless second is empty, the second as
// that.
func (s *proposedChangeSteps) eventually(ctx context.Context, token, titles, module, commit, branch, name, second, replica string) error {
	var last string
	err := deps.Eventually(ctx, "the module's test runs on "+branch, func(ctx context.Context) (bool, error) {
		runs, err := s.tests(ctx, token, module, replica)
		if err != nil {
			return false, err
		}
		runs = slices.DeleteFunc(runs, func(t testRun) bool { return t.Branch != branch || t.Commit.Hash != s.w.IDs[commit] })
		got := make([]string, len(runs))
		for i, t := range runs {
			got[i] = t.Title
			if t.TriggeredBy != nil && *t.TriggeredBy != "" {
				return false, fmt.Errorf("%w: the run %s is triggered by %q", harness.ErrStep, t.ID, *t.TriggeredBy)
			}
		}
		last = strings.Join(got, ", ")
		if last != titles || len(runs) == 0 {
			return false, nil
		}
		s.w.IDs[name] = runs[0].ID
		if second != "" {
			if len(runs) < 2 {
				return false, fmt.Errorf("%w: one run is titled %q", harness.ErrStep, titles)
			}
			s.w.IDs[second] = runs[1].ID
		}
		return true, nil
	})
	if err != nil {
		return fmt.Errorf("%w: the runs on %s are titled %q, want %q: %w", harness.ErrStep, branch, last, titles, err)
	}
	return nil
}

func (s *proposedChangeSteps) count(ctx context.Context, token string, n int, module, replica string) error {
	runs, err := s.tests(ctx, token, module, replica)
	if err != nil {
		return err
	}
	if len(runs) != n {
		return fmt.Errorf("%w: the module has %d test runs %+v, want %d", harness.ErrStep, len(runs), runs, n)
	}
	return nil
}

// requests waits for the module's view to list the pull requests ids, in
// order, the first with runs, each kept name comma-separated.
func (s *proposedChangeSteps) requests(ctx context.Context, token, ids, module, runs, replica string) error {
	var last string
	err := deps.Eventually(ctx, "the module's pull requests", func(ctx context.Context) (bool, error) {
		r, err := s.w.Do(ctx, replica, token, http.MethodGet, "/api/v1/modules/"+module, nil)
		if err != nil {
			return false, err //nolint:wrapcheck // the harness names the request
		}
		var view struct {
			PullRequests []struct {
				ID         string `json:"id"`
				Title      string `json:"title"`
				HeadBranch string `json:"headBranch"`
				URL        string `json:"url"`
				Runs       []struct {
					ID string `json:"id"`
				} `json:"runs"`
			} `json:"pullRequests"`
		}
		if r.Status != http.StatusOK || json.Unmarshal(r.Body, &view) != nil || view.PullRequests == nil {
			return false, fmt.Errorf("%w: not a module: %d %s", harness.ErrStep, r.Status, r.Body)
		}
		last = fmt.Sprintf("%+v", view.PullRequests)
		var got, linked, want []string
		for _, p := range view.PullRequests {
			got = append(got, p.ID)
			if p.Title == "" || p.HeadBranch == "" || p.URL == "" {
				return false, fmt.Errorf("%w: a pull request lacks its title, branch or URL: %s", harness.ErrStep, last)
			}
		}
		if strings.Join(got, ",") != ids {
			return false, nil
		}
		if ids == "" {
			return true, nil
		}
		for _, run := range view.PullRequests[0].Runs {
			linked = append(linked, run.ID)
		}
		for name := range strings.SplitSeq(runs, ",") {
			want = append(want, s.w.IDs[name])
		}
		return slices.Equal(linked, want), nil
	})
	if err != nil {
		return fmt.Errorf("%w: the module lists %s, want %q with the runs %q: %w", harness.ErrStep, last, ids, runs, err)
	}
	return nil
}
