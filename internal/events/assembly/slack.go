package assembly

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/slack"
	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/teams"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/webhooks"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
)

// SlackApp is one Slack app of the installation's and the Slack it is in.
// Without credentials the installation has none, and URL and AnswersURL
// still say where accounts' own apps are.
type SlackApp struct {
	ClientID      string `mapstructure:"client_id"`
	ClientSecret  string `mapstructure:"client_secret"`
	SigningSecret string `mapstructure:"signing_secret"`
	// URL is the origin of the web API and AnswersURL the one that takes
	// answers to commands and buttons.
	URL        string `mapstructure:"url"`
	AnswersURL string `mapstructure:"answers_url"`
}

// SlackSettings are keyed below slack: the app for commercial Slack, and the
// one for GovSlack.
//
// ref: decision 0015 § "Slack, Teams and pull requests"
type SlackSettings struct {
	SlackApp `mapstructure:",squash"`

	GovSlack SlackApp `mapstructure:"govslack"`
}

// DefaultSlack has no app.
func DefaultSlack() SlackSettings {
	return SlackSettings{
		SlackApp: SlackApp{URL: "https://slack.com", AnswersURL: "https://hooks.slack.com"},
		GovSlack: SlackApp{URL: "https://slack-gov.com", AnswersURL: "https://hooks.slack-gov.com"},
	}
}

func (a SlackApp) validate(prefix string) error {
	var errs []error
	set := 0
	for _, value := range []string{a.ClientID, a.ClientSecret, a.SigningSecret} {
		if value != "" {
			set++
		}
	}
	if set != 0 && set != 3 {
		errs = append(errs, fmt.Errorf("%w: %[2]s.client_id, %[2]s.client_secret and %[2]s.signing_secret must be set together", ErrConfig, prefix))
	}
	if a.SigningSecret != "" && webhooks.ShortSecret([]byte(a.SigningSecret)) {
		errs = append(errs, fmt.Errorf("%w: %s.signing_secret must hold at least %d bytes in FIPS 140-3 mode", ErrConfig, prefix, webhooks.MinFIPSSecret))
	}
	for name, value := range map[string]string{"url": a.URL, "answers_url": a.AnswersURL} {
		u, err := url.Parse(value)
		if err != nil || u.Scheme != "https" && u.Scheme != "http" || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.User != nil {
			errs = append(errs, fmt.Errorf("%w: %s.%s must be an origin, such as https://slack.com", ErrConfig, prefix, name))
		}
	}
	return errors.Join(errs...)
}

// Validate refuses half an app, a secret that can check no request and an address that is no origin.
func (s SlackSettings) Validate() error {
	return errors.Join(s.validate("slack"), s.GovSlack.validate("slack.govslack"))
}

func (a SlackApp) credentials() *connecting.Credentials {
	if a.ClientID == "" {
		return nil
	}
	return &connecting.Credentials{
		ClientID: a.ClientID, ClientSecret: crypt.NewValue([]byte(a.ClientSecret)), SigningSecret: crypt.NewValue([]byte(a.SigningSecret)),
	}
}

func (s SlackSettings) hosts() slack.Hosts {
	return slack.Hosts{
		connecting.Commercial: {API: s.URL, Answers: s.AnswersURL}, connecting.GovSlack: {API: s.GovSlack.URL, Answers: s.GovSlack.AnswersURL},
	}
}

// The routes beside the API that Slack calls and that it sends an admin's
// browser back to.
const (
	SlackInboundPattern  = connecting.InboundPattern
	SlackCallbackPattern = connecting.CallbackPattern
)

// Routes mounts what is served beside the API on r. A nil domain's receivers
// answer 503.
func (d *Domain) Routes(r chi.Router) {
	inbound, bots := slack.NewReceiver(slack.ReceiverDeps{}), teams.NewReceiver(teams.ReceiverDeps{})
	if d != nil {
		inbound, bots = d.fromSlack, d.fromTeams
	}
	r.Method(http.MethodPost, SlackInboundPattern, inbound)
	r.Method(http.MethodPost, TeamsInboundPattern, bots)
	r.Method(http.MethodGet, SlackCallbackPattern, d.API().SlackCallback())
}

// slackDocs is where the answer to help sends a person.
const slackDocs = "https://github.com/weaveplatform/infraweave/blob/main/docs/implementation/slack.md"
