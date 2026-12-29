package teams_test

import (
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/teams"
	"github.com/weaveplatform/infraweave/test/teamsapi"
)

const (
	tenant = "11111111-1111-4111-8111-111111111111"
	botID  = "22222222-2222-4222-8222-222222222222"
	secret = "the-client-secret-of-the-bot"
)

func microsoft(t *testing.T) *teamsapi.Server {
	t.Helper()
	s, err := teamsapi.New(t.Context(), teamsapi.App{Tenant: tenant, ID: botID, Secret: secret})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func hosts(s *teamsapi.Server) teams.Hosts {
	return teams.Hosts{Login: s.URL, Metadata: s.Metadata()}
}

func bearer(t *testing.T, s *teamsapi.Server, token teamsapi.Token) string {
	t.Helper()
	if token.Audience == "" {
		token.Audience = botID
	}
	header, err := s.Bearer(token)
	if err != nil {
		t.Fatal(err)
	}
	return header
}

func addKey(t *testing.T, s *teamsapi.Server, id string, services ...string) {
	t.Helper()
	if err := s.AddKey(id, services...); err != nil {
		t.Fatal(err)
	}
}

// fetched counts how often the signing keys were asked for.
func fetched(s *teamsapi.Server) int {
	return len(slices.DeleteFunc(s.Calls(), func(c string) bool { return c != teamsapi.Keys }))
}

func accept(t *testing.T, v *teams.Verifier, header, service, address string) error {
	t.Helper()
	signed, err := v.Verify(t.Context(), header, botID)
	if err != nil {
		return err //nolint:wrapcheck // the error under test
	}
	_, err = signed.Vouches(service, address)
	return err //nolint:wrapcheck // as above
}

func TestUnitARequestOfTeamsIsAccepted(t *testing.T) {
	s := microsoft(t)
	v := teams.NewVerifier(hosts(s), time.Now)
	for name, token := range map[string]teamsapi.Token{
		"now":                        {},
		"expired four minutes ago":   {Expires: time.Now().Add(-4 * time.Minute)},
		"with an address in capital": {ServiceURL: s.URL + "/TEAMS"},
	} {
		if err := accept(t, v, bearer(t, s, token), teamsapi.Channel, s.ServiceURL()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestUnitATokenOfAnotherIssuerIsRefused(t *testing.T) {
	refused(t, teamsapi.Token{Issuer: "https://sts.windows.net/" + tenant + "/"}, teams.ErrToken)
}

func TestUnitATokenForAnotherBotIsRefused(t *testing.T) {
	refused(t, teamsapi.Token{Audience: "33333333-3333-4333-8333-333333333333"}, teams.ErrToken)
}

func TestUnitATokenWithAnotherKeysSignatureIsRefused(t *testing.T) {
	s := microsoft(t)
	other := microsoft(t)
	v := teams.NewVerifier(hosts(s), time.Now)
	if err := accept(t, v, bearer(t, other, teamsapi.Token{ServiceURL: s.ServiceURL()}), teamsapi.Channel, s.ServiceURL()); !errors.Is(err, teams.ErrToken) {
		t.Errorf("a signature of a key with the same name: %v", err)
	}
}

func TestUnitATokenSignedWithAnotherAlgorithmIsRefused(t *testing.T) {
	refused(t, teamsapi.Token{Method: jwt.SigningMethodHS256, Secret: []byte("a secret that anybody can choose")}, teams.ErrToken)
	refused(t, teamsapi.Token{Method: jwt.SigningMethodRS512}, teams.ErrToken)
}

func TestUnitAnExpiredTokenIsRefused(t *testing.T) {
	refused(t, teamsapi.Token{Expires: time.Now().Add(-6 * time.Minute)}, teams.ErrToken)
	refused(t, teamsapi.Token{Expires: time.Now().Add(2 * time.Hour)}, teams.ErrToken)
}

func TestUnitARequestForAnotherAddressIsRefused(t *testing.T) {
	refused(t, teamsapi.Token{ServiceURL: "https://attacker.example.com/teams/"}, teams.ErrOrigin)
}

func TestUnitARequestOfAnotherServiceIsRefused(t *testing.T) {
	s := microsoft(t)
	v := teams.NewVerifier(hosts(s), time.Now)
	for _, service := range []string{"directline", "webchat", "", "MSTEAMS"} {
		if err := accept(t, v, bearer(t, s, teamsapi.Token{}), service, s.ServiceURL()); !errors.Is(err, teams.ErrOrigin) {
			t.Errorf("%q: %v", service, err)
		}
	}
}

func TestUnitAKeyThatIsNotEndorsedForTeamsIsRefused(t *testing.T) {
	s := microsoft(t)
	addKey(t, s, "telephony", "directlinespeech", "telephony")
	addKey(t, s, "none")
	v := teams.NewVerifier(hosts(s), time.Now)
	for _, key := range []string{"telephony", "none"} {
		if err := accept(t, v, bearer(t, s, teamsapi.Token{Key: key}), teamsapi.Channel, s.ServiceURL()); !errors.Is(err, teams.ErrOrigin) {
			t.Errorf("a request signed with the key %s: %v", key, err)
		}
	}
}

func TestUnitARequestWithoutATokenIsRefused(t *testing.T) {
	v := teams.NewVerifier(hosts(microsoft(t)), time.Now)
	for _, header := range []string{"", "Bearer ", "Bearer x.y.z", "Basic dXNlcjpwYXNz"} {
		if err := accept(t, v, header, teamsapi.Channel, ""); !errors.Is(err, teams.ErrToken) {
			t.Errorf("%q: %v", header, err)
		}
	}
}

func refused(t *testing.T, token teamsapi.Token, want error) {
	t.Helper()
	s := microsoft(t)
	if err := accept(t, teams.NewVerifier(hosts(s), time.Now), bearer(t, s, token), teamsapi.Channel, s.ServiceURL()); !errors.Is(err, want) {
		t.Errorf("a request with %+v: %v, want %v", token, err, want)
	}
}

func TestUnitAKeyPublishedLaterIsFetchedOnce(t *testing.T) {
	s := microsoft(t)
	at := time.Now()
	v := teams.NewVerifier(hosts(s), func() time.Time { return at })
	if err := accept(t, v, bearer(t, s, teamsapi.Token{}), teamsapi.Channel, s.ServiceURL()); err != nil {
		t.Fatal(err)
	}
	addKey(t, s, "second", teamsapi.Channel)
	if err := accept(t, v, bearer(t, s, teamsapi.Token{Key: "second"}), teamsapi.Channel, s.ServiceURL()); err != nil {
		t.Errorf("a key published after the first request: %v", err)
	}
	before := fetched(s)
	unknown := microsoft(t)
	addKey(t, unknown, "nobody's", teamsapi.Channel)
	for range 20 {
		if err := accept(t, v, bearer(t, unknown, teamsapi.Token{Key: "nobody's"}), teamsapi.Channel, unknown.ServiceURL()); !errors.Is(err, teams.ErrToken) {
			t.Fatalf("a key nobody published: %v", err)
		}
	}
	if n := fetched(s); n != before {
		t.Errorf("20 requests with an unknown key had the keys fetched %d times", n-before)
	}
	at = at.Add(2 * time.Minute)
	addKey(t, s, "third", teamsapi.Channel)
	if err := accept(t, v, bearer(t, s, teamsapi.Token{Key: "third"}), teamsapi.Channel, s.ServiceURL()); err != nil {
		t.Errorf("a key published a while later: %v", err)
	}
}

func TestUnitAKeyThatIsNoLongerPublishedStopsCounting(t *testing.T) {
	s := microsoft(t)
	addKey(t, s, "second", teamsapi.Channel)
	at := time.Now()
	v := teams.NewVerifier(hosts(s), func() time.Time { return at })
	ask := func(key string) error {
		header := bearer(t, s, teamsapi.Token{Key: key, Expires: at.Add(30 * time.Minute)})
		return accept(t, v, header, teamsapi.Channel, s.ServiceURL())
	}
	if err := ask(teamsapi.FirstKey); err != nil {
		t.Fatal(err)
	}
	s.HideKey(teamsapi.FirstKey)
	at = at.Add(13 * time.Hour)
	if err := ask(teamsapi.FirstKey); !errors.Is(err, teams.ErrToken) {
		t.Errorf("a key that was withdrawn: %v", err)
	}
	at = at.Add(13 * time.Hour)
	s.Fail(teamsapi.Keys, teamsapi.Failure{Status: http.StatusServiceUnavailable})
	if err := ask("second"); err != nil {
		t.Errorf("a key that could not be read again for a moment: %v", err)
	}
	at = at.Add(12 * time.Hour)
	s.Fail(teamsapi.Keys, teamsapi.Failure{Status: http.StatusServiceUnavailable})
	if err := ask("second"); err == nil || errors.Is(err, teams.ErrToken) || errors.Is(err, teams.ErrOrigin) {
		t.Errorf("a key nobody could read again for over a day: %v", err)
	}
	if err := ask("second"); err == nil {
		t.Error("the keys were asked for again at once")
	}
	at = at.Add(2 * time.Minute)
	if err := ask("second"); err != nil {
		t.Errorf("a key that can be read again: %v", err)
	}
}
