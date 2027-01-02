package platform

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync"

	"github.com/cucumber/godog"
	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
	"github.com/weaveplatform/infraweave/test/deps"
)

// healthSteps read the health of integrations whose provider is a host that
// answers every request alike.
//
// ref: decision 0017 § "Integration status"
type healthSteps struct {
	w    *harness.World
	host *httptest.Server

	mu     sync.Mutex
	status int
}

func (s *healthSteps) register(sc *godog.ScenarioContext) {
	sc.After(func(ctx context.Context, _ *godog.Scenario, _ error) (context.Context, error) {
		if s.host != nil {
			s.host.Close()
		}
		return ctx, nil
	})
	harness.ProcessOnly(sc, `^a GitLab host that answers every request with (\d+) and the token it was sent, kept as "(\w+)"$`, s.start)
	harness.ProcessOnly(sc, `^the GitLab host answers every request with (\d+)$`, s.answer)
	harness.ProcessOnly(sc, `^token "(\w+)" tests the GitLab integration "(\w+)" (\d+) times? through ([AB])$`, s.test)
	harness.ProcessOnly(sc, `^token "(\w+)" eventually reads at "([^"]+)" the health '([^']+)' through ([AB])$`, s.eventually)
}

func (s *healthSteps) start(status int, name string) {
	s.answer(status)
	routes := chi.NewRouter()
	routes.HandleFunc("/*", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(s.status)
		_, _ = io.WriteString(w, `{"message":"answered `+r.Header.Get("Private-Token")+`"}`)
	})
	// Every httptest server has the same certificate, so the servers of a
	// @gitlab scenario trust this one as they do its fake.
	s.host = httptest.NewTLSServer(routes)
	s.w.IDs[name] = s.host.URL
}

func (s *healthSteps) answer(status int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = status
}

func (s *healthSteps) test(ctx context.Context, token, integration string, times int, replica string) error {
	for range times {
		path := "/api/v1/vcs-integrations/" + s.w.IDs[integration] + "/test?provider=GITLAB"
		if resp, err := s.w.Do(ctx, replica, token, http.MethodGet, path, nil); err != nil || resp.Status != http.StatusOK {
			return fmt.Errorf("%w: GET %s answered %d: %s, %w", harness.ErrStep, path, resp.Status, resp.Body, err)
		}
	}
	return nil
}

// eventually waits for a health that has the members of want, and the times
// its status and its error call for.
func (s *healthSteps) eventually(ctx context.Context, token, path, want, replica string) error {
	var expected map[string]any
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		return fmt.Errorf("decode %s: %w", want, err)
	}
	path = s.w.Resolve(path)
	return deps.Eventually(ctx, "the health at "+path, func(ctx context.Context) (bool, error) {
		resp, err := s.w.Do(ctx, replica, token, http.MethodGet, path, nil)
		if err != nil {
			return false, err
		}
		var got struct {
			Health map[string]any `json:"health"`
		}
		if err := json.Unmarshal(resp.Body, &got); err != nil {
			return false, fmt.Errorf("decode %s: %w", resp.Body, err)
		}
		for name, value := range expected {
			if !reflect.DeepEqual(got.Health[name], value) {
				return false, fmt.Errorf("%w: the health is %v", harness.ErrStep, got.Health)
			}
		}
		if (got.Health["lastError"] == nil) != (got.Health["lastFailureAt"] == nil) ||
			got.Health["status"] == "HEALTHY" && got.Health["lastSuccessAt"] == nil {
			return false, fmt.Errorf("%w: the health lacks a time: %v", harness.ErrStep, got.Health)
		}
		return true, nil
	})
}
