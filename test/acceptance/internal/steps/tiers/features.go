package tiers

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// featureSteps are the steps of the feature catalogue on the served API.
type featureSteps struct{ w *harness.World }

func (s *featureSteps) register(sc *godog.ScenarioContext) {
	harness.ProcessOnly(sc,
		`^a running infraweave server whose features\.disabled is "([^"]+)"$`,
		s.runningSwitchedOff,
	)
	sc.Step(`^the installation seeds the tiers "([^"]+)"$`, s.seededTiers)
	sc.Step(`^the problem names the feature "([a-z-]+)"$`, s.namesFeature)
	sc.Step(`^"([A-Z]+) ([^"]+)" on the API listener answers (\d+)$`, s.apiAnswers)
	sc.Step(`^"([A-Z]+) ([^"]+)" on the API listener answers '([^']*)'$`, s.apiAnswersJSON)
	sc.Step(
		`^"([A-Z]+) ([^"]+)" with '([^']*)' on the API listener answers a (\d+) problem "([a-z-]+)"$`,
		s.apiBodyProblem,
	)
	sc.Step(`^the tier features read on the API listener (hold|lack) "([a-z-]+)"$`, s.tierFeatures)
	harness.ProcessOnly(sc,
		`^the accountAdmin organization is on the (Free|Starter) tier with billing on, its (\d+) seats taken$`,
		s.seatsTaken,
	)
	sc.Step(
		`^the otherAccount key's first use through (A|B) answers a (\d+) problem "([a-z-]+)"$`,
		s.firstUse,
	)
	sc.Step(
		`^the problem names the limit "([a-z-]+)" of the (organization|account) at (\d+)$`,
		s.namesLimit,
	)
}

// seatsTaken fills a seeded tier's seats: the accountAdmin key and active members.
// The otherAccount key remains unused, so its exchange would take one more seat.
// The notification makes every replica reread billing, as an operator edit does.
func (s *featureSteps) seatsTaken(ctx context.Context, tier string, count int) error {
	db, err := s.w.Querier(ctx)
	if err != nil {
		return err
	}
	if err := harness.OtherAccount.Seed(ctx, db); err != nil {
		return fmt.Errorf("seed the otherAccount tenant: %w", err)
	}
	_, err = db.Query(ctx, fmt.Sprintf(`
 UPDATE organization_entitlements SET tier = '%[3]s' WHERE organization_id = '%[1]s';
 INSERT INTO members (organization_id, id, login, name, email, status)
 SELECT '%[1]s', gen_random_uuid(), 'seat-' || n, 'Seat ' || n, 'seat-' || n || '@example.com', 'active'
 FROM generate_series(1, %[4]d) n;
 INSERT INTO account_users (account_id, organization_id, member_id)
 SELECT '%[2]s', '%[1]s', id FROM members WHERE organization_id = '%[1]s' AND login LIKE 'seat-%%';
 UPDATE billing SET enabled = true;
 SELECT pg_notify('infraweave_invalidate', 'features:billing');`,
		harness.UUIDOf(harness.AccountAdmin.Org), harness.UUIDOf(harness.AccountAdmin.Account), tier, count-1))
	return err //nolint:wrapcheck // the querier names the query
}

// firstUse exchanges the otherAccount key, which has never been used.
func (s *featureSteps) firstUse(ctx context.Context, name, code, slug string) error {
	resp, err := s.w.SendThrough(ctx, name, http.MethodPost, "/api/v1/auth/token",
		map[string]string{"id": harness.OtherAccount.Key, "secret": harness.OtherAccount.Secret()})
	if err != nil {
		return err
	}
	return harness.IsProblem(resp, "the otherAccount key's first use", code, slug)
}

// namesLimit checks the last answer's limit-reached members.
func (s *featureSteps) namesLimit(limit, scope string, value int64) error {
	var p struct {
		Limit string `json:"limit"`
		Scope string `json:"scope"`
		Value *int64 `json:"value"`
	}
	if err := json.Unmarshal(s.w.Last().Body, &p); err != nil {
		return fmt.Errorf(
			"%w: the answer is not a problem: %w: %s",
			harness.ErrStep,
			err,
			s.w.Last().Body,
		)
	}
	if p.Limit != limit || p.Scope != scope || p.Value == nil || *p.Value != value {
		return fmt.Errorf("%w: the problem names %s", harness.ErrStep, s.w.Last().Body)
	}
	return nil
}

func (s *featureSteps) apiAnswers(ctx context.Context, method, path, code string) error {
	resp, err := s.w.Send(ctx, method, "API", path)
	if err != nil {
		return err
	}
	if strconv.Itoa(resp.Status) != code {
		return fmt.Errorf(
			"%w: %s %s answered %d, want %s: %s",
			harness.ErrStep,
			method,
			path,
			resp.Status,
			code,
			resp.Body,
		)
	}
	return nil
}

// apiBodyProblem sends body, a JSON document, on the API listener: an
// option of a feature is a member of a request's body.
func (s *featureSteps) apiBodyProblem(ctx context.Context, method, path, body, code, slug string) error {
	resp, err := s.w.API.Do(ctx, method, path, json.RawMessage(body))
	if resp == nil {
		return err //nolint:wrapcheck // the client names the request
	}
	r := harness.Response{Status: resp.Status, Header: resp.Header, Body: resp.Body, Err: err}
	s.w.Sent = append(s.w.Sent, r)
	return harness.IsProblem(r, method+" "+path, code, slug)
}

func (s *featureSteps) apiAnswersJSON(ctx context.Context, method, path, want string) error {
	resp, err := s.w.Send(ctx, method, "API", path)
	if err != nil {
		return err
	}
	return harness.Answered(resp, method+" "+path, want)
}

// tierFeatures reads every page of the entitlement and checks that it
// holds or lacks feature.
func (s *featureSteps) tierFeatures(ctx context.Context, which, feature string) error {
	var held []string
	path := "/api/v1/tier-features"
	for {
		resp, err := s.w.Send(ctx, http.MethodGet, "API", path)
		if err != nil {
			return err
		}
		var page struct {
			Items      []string `json:"items"`
			NextCursor *string  `json:"nextCursor"`
		}
		if resp.Status != http.StatusOK || json.Unmarshal(resp.Body, &page) != nil {
			return fmt.Errorf(
				"%w: GET %s answered %d: %s",
				harness.ErrStep,
				path,
				resp.Status,
				resp.Body,
			)
		}
		held = append(held, page.Items...)
		if page.NextCursor == nil {
			break
		}
		path = "/api/v1/tier-features?cursor=" + url.QueryEscape(*page.NextCursor)
	}
	if slices.Contains(held, feature) != (which == "hold") {
		return fmt.Errorf("%w: the tier features are %v, which do not %s %q", harness.ErrStep, held,
			which, feature)
	}
	return nil
}

// runningSwitchedOff starts the scenario's server with the comma-separated
// features switched off for the installation.
func (s *featureSteps) runningSwitchedOff(ctx context.Context, names string) error {
	off := strings.Split(names, ",")
	for i := range off {
		off[i] = strings.TrimSpace(off[i])
	}
	s.w.Settings["features"] = map[string]any{"disabled": off}
	_, err := s.w.StartServer(ctx, nil)
	return err
}

// namesFeature checks the last answer's feature member, which the SDK's
// Problem does not carry.
func (s *featureSteps) namesFeature(feature string) error {
	var p struct {
		Feature string `json:"feature"`
	}
	if err := json.Unmarshal(s.w.Last().Body, &p); err != nil {
		return fmt.Errorf(
			"%w: the answer is not a problem: %w: %s",
			harness.ErrStep,
			err,
			s.w.Last().Body,
		)
	}
	if p.Feature != feature {
		return fmt.Errorf(
			"%w: the problem names feature %q, want %q",
			harness.ErrStep,
			p.Feature,
			feature,
		)
	}
	return nil
}

// seededTiers checks a fresh installation's complete operator tier listing.
func (s *featureSteps) seededTiers(ctx context.Context, want string) error {
	resp, err := s.w.Do(ctx, "A", "op", http.MethodGet, "/operator/v1/tiers", nil)
	if err != nil {
		return err
	}
	var page struct {
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
		NextCursor *string `json:"nextCursor"`
	}
	if resp.Status != http.StatusOK || json.Unmarshal(resp.Body, &page) != nil {
		return fmt.Errorf("%w: tiers answered %d: %s", harness.ErrStep, resp.Status, resp.Body)
	}
	names := make([]string, len(page.Items))
	for i, tier := range page.Items {
		names[i] = tier.Name
	}
	if page.NextCursor != nil || strings.Join(names, ", ") != want {
		return fmt.Errorf("%w: seeded tiers %v, next cursor %v", harness.ErrStep, names, page.NextCursor)
	}
	return nil
}
