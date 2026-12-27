package events

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// inbox holds the notifications a scenario names.
type inbox struct {
	w    *harness.World
	kept map[string]api.Notification
	// searched is when open last searched.
	searched time.Time
}

// spacing keeps the polled searches below the rate at which the budget of
// expensive requests refills, which the scenario's own requests share.
const spacing = 2 * time.Second

func registerInbox(sc *godog.ScenarioContext, w *harness.World) {
	s := &inbox{w: w, kept: map[string]api.Notification{}}
	sc.Step(`^token "(\w+)" eventually finds (\d+) open notifications? of "([^"]+)", kept as "(\w+)", through ([AB])$`, s.eventually)
	sc.Step(`^the notification "(\w+)" has the title "([^"]+)" and occurred (\d+) times?$`, s.has)
	sc.Step(`^the notification "(\w+)" has the body:$`, s.body)
	sc.Step(`^token "(\w+)" eventually reads that the notification "(\w+)" occurred (\d+) times through ([AB])$`, s.occurred)
	sc.Step(`^token "(\w+)" eventually reads that (\d+) notifications? (?:is|are) suggested for the target "([^"]+)" through ([AB])$`, s.suggested)
	sc.Step(`^the answer is no notification$`, func() error { return s.answered() })
	sc.Step(`^the answer is the dismissed notification "(\w+)"$`, func(name string) error { return s.answered(name) })
	sc.Step(`^the notifications "(\w+)" and "(\w+)" are of one group$`, s.grouped)
	sc.Step(`^token "(\w+)" is refused every operation of the inbox over the notification "(\w+)" through ([AB])$`, s.refused)
	sc.Step(`^token "(\w+)" finds and dismisses nothing in its inbox over the notification "(\w+)" through ([AB])$`, s.elsewhere)
	harness.ProcessOnly(sc, `^every commit check of the account has been reported or given up$`, func(ctx context.Context) error {
		return deps.Eventually(ctx, "every commit check ends", func(ctx context.Context) (bool, error) {
			var waiting, checks int
			err := w.Row(ctx, `SELECT count(*) FILTER (WHERE state IN ('pending', 'running'))
					+ (SELECT count(*) FROM events WHERE account_id = $1 AND fanned_out_at IS NULL), count(*) FILTER (WHERE kind = 'vcs.report_check')
				FROM jobs WHERE account_id = $1 AND kind IN ('events.fanout', 'events.consume', 'vcs.report_check')`,
				[]any{harness.UUIDOf(harness.AccountAdmin.Account)}, &waiting, &checks)
			return waiting == 0 && checks > 0, err
		})
	})
	harness.ProcessOnly(sc, `^the account's inbox eventually holds an entry$`, func(ctx context.Context) error {
		return deps.Eventually(ctx, "an entry of the inbox", func(ctx context.Context) (bool, error) {
			var n int
			err := w.Row(ctx, `SELECT count(*) FROM notifications WHERE account_id = $1`, []any{harness.UUIDOf(harness.AccountAdmin.Account)}, &n)
			return n > 0, err
		})
	})
}

// open are the open notifications of target, nil when it searched less
// than spacing ago or the server asks the caller to wait.
func (s *inbox) open(ctx context.Context, token, target, replica string) ([]api.Notification, error) {
	if time.Since(s.searched) < spacing {
		return nil, nil
	}
	s.searched = time.Now()
	body, err := json.Marshal(map[string]any{"predicates": []any{
		map[string]any{"field": "target", "constraint": map[string]any{"stringEquals": []string{target}}},
		map[string]any{"field": "dismissed", "constraint": map[string]any{"booleanEquals": []bool{false}}},
	}})
	if err != nil {
		return nil, fmt.Errorf("encode a search: %w", err)
	}
	answer, err := s.w.Do(ctx, replica, token, http.MethodPost, "/api/v1/notifications/search", json.RawMessage(body))
	if answer.Status == 0 {
		return nil, err
	}
	if answer.Status == http.StatusTooManyRequests {
		return nil, nil
	}
	var page api.SearchNotificationsOutput
	if err := json.Unmarshal(answer.Body, &page); err != nil || answer.Status != http.StatusOK {
		return nil, fmt.Errorf("%w: the search answered %d: %s", harness.ErrStep, answer.Status, answer.Body)
	}
	out := make([]api.Notification, 0, len(page.Edges))
	for _, e := range page.Edges {
		out = append(out, e.Node)
	}
	return out, nil
}

// eventually keeps the latest of the open notifications of target.
func (s *inbox) eventually(ctx context.Context, token string, want int, target, name, replica string) error {
	var found []api.Notification
	if err := deps.Eventually(ctx, "the open notifications", func(ctx context.Context) (bool, error) {
		got, err := s.open(ctx, token, s.w.Resolve(target), replica)
		if err == nil && got != nil {
			found = got
		}
		return len(got) == want, err
	}); err != nil {
		return fmt.Errorf("%w; the last answer was %+v", err, found)
	}
	s.kept[name] = found[0]
	s.w.IDs[name], s.w.IDs[name+"-group"] = found[0].Id, found[0].GroupingKey
	return nil
}

func (s *inbox) has(name, title string, occurrences int32) error {
	if n := s.kept[name]; n.Title != title || n.OccurrencesCount != occurrences {
		return fmt.Errorf("%w: the notification is %+v", harness.ErrStep, n)
	}
	return nil
}

func (s *inbox) body(name string, body *godog.DocString) error {
	if n := s.kept[name]; strings.TrimSuffix(n.Body, "\n") != body.Content {
		return fmt.Errorf("%w: the notification's body is %q", harness.ErrStep, n.Body)
	}
	return nil
}

func (s *inbox) occurred(ctx context.Context, token, name string, want int32, replica string) error {
	kept := s.kept[name]
	var last []api.Notification
	if err := deps.Eventually(ctx, "the notification's repeat", func(ctx context.Context) (bool, error) {
		got, err := s.open(ctx, token, kept.Target, replica)
		if got != nil {
			last = got
		}
		return len(got) == 1 && got[0].Id == kept.Id && got[0].OccurrencesCount == want && got[0].LastOccurrenceAt >= kept.LastOccurrenceAt, err
	}); err != nil {
		return fmt.Errorf("%w; the last answer was %+v", err, last)
	}
	return nil
}

func (s *inbox) suggested(ctx context.Context, token string, want int32, target, replica string) error {
	return deps.Eventually(ctx, "the suggested targets", func(ctx context.Context) (bool, error) {
		answer, err := s.w.Do(ctx, replica, token, http.MethodPost, "/api/v1/notifications/search/suggestions", json.RawMessage(`{"fields":["target"]}`))
		if answer.Status != http.StatusOK {
			return false, err
		}
		var got api.SearchSuggestionsOutput
		if err := json.Unmarshal(answer.Body, &got); err != nil {
			return false, fmt.Errorf("decode the suggestions: %w", err)
		}
		return got.FilteredCount == want && strings.Contains(string(answer.Body), `"`+target+`"`), nil
	})
}

// answered checks that the last answer lists names' notifications alone,
// dismissed.
func (s *inbox) answered(names ...string) error {
	var got []api.Notification
	if err := json.Unmarshal(s.w.Last().Body, &got); err != nil || got == nil || len(got) != len(names) {
		return fmt.Errorf("%w: the answer is not %q: %s", harness.ErrStep, names, s.w.Last().Body)
	}
	for i, name := range names {
		if got[i].Id != s.kept[name].Id || !got[i].Dismissed {
			return fmt.Errorf("%w: the answer is not the dismissed %s: %s", harness.ErrStep, name, s.w.Last().Body)
		}
	}
	return nil
}

func (s *inbox) grouped(a, b string) error {
	if s.kept[a].GroupingKey != s.kept[b].GroupingKey || s.kept[a].Id == s.kept[b].Id {
		return fmt.Errorf("%w: %+v and %+v", harness.ErrStep, s.kept[a], s.kept[b])
	}
	return nil
}

// call is one operation of the inbox and what it answers an account that
// has no notification.
type call struct{ method, path, body, empty string }

func (s *inbox) calls(name string) []call {
	n := s.kept[name]
	return []call{
		{http.MethodGet, "/api/v1/notification-count", "", "0"},
		{http.MethodPost, "/api/v1/notifications/search", "{}", `"edges":[]`},
		{http.MethodPost, "/api/v1/notifications/search/suggestions", "{}", `"filteredCount":0`},
		{http.MethodPost, "/api/v1/notifications/dismiss", `{"ids":["` + n.Id + `"]}`, "[]"},
		{http.MethodPost, "/api/v1/notification-groups/" + n.GroupingKey + "/dismiss", "", "[]"},
		{http.MethodPost, "/api/v1/notifications/dismiss-all", "", "0"},
	}
}

func (s *inbox) send(ctx context.Context, c call, token, replica string) (harness.Response, error) {
	var body json.RawMessage
	if c.body != "" {
		body = json.RawMessage(c.body)
	}
	answer, err := s.w.Do(ctx, replica, token, c.method, c.path, body)
	if answer.Status == 0 {
		return answer, err
	}
	return answer, nil
}

func (s *inbox) refused(ctx context.Context, token, name, replica string) error {
	for _, c := range s.calls(name) {
		answer, err := s.send(ctx, c, token, replica)
		if err != nil {
			return err
		}
		if err := harness.IsProblem(answer, c.path, "403", "forbidden"); err != nil {
			return err
		}
	}
	return nil
}

func (s *inbox) elsewhere(ctx context.Context, token, name, replica string) error {
	for _, c := range s.calls(name) {
		answer, err := s.send(ctx, c, token, replica)
		if err != nil {
			return err
		}
		if answer.Status != http.StatusOK || !strings.Contains(string(answer.Body), c.empty) || strings.Contains(string(answer.Body), s.kept[name].Id) {
			return fmt.Errorf("%w: %s answered %d, not %s: %s", harness.ErrStep, c.path, answer.Status, c.empty, answer.Body)
		}
	}
	return nil
}
