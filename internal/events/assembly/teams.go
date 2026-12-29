package assembly

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/teams"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
)

// TeamsSettings are keyed below teams: the installation's bot, which accounts
// without a bot of their own use, or none.
//
// ref: decision 0015 § "Slack, Teams and pull requests"
type TeamsSettings struct {
	TenantID     string `mapstructure:"tenant_id"`
	AppID        string `mapstructure:"app_id"`
	ClientSecret string `mapstructure:"client_secret"`
	Cloud        string `mapstructure:"cloud"`
	// LoginURL is the origin that gives bots their tokens, and MetadataURL
	// where the keys are named that sign what Teams sends.
	LoginURL    string `mapstructure:"login_url"`
	MetadataURL string `mapstructure:"metadata_url"`
}

// DefaultTeams has no bot. Its addresses serve commercial tenants and those in
// GCC alike.
func DefaultTeams() TeamsSettings {
	return TeamsSettings{
		Cloud: string(joining.Commercial), LoginURL: "https://login.microsoftonline.com",
		MetadataURL: "https://login.botframework.com/v1/.well-known/openidconfiguration",
	}
}

// Validate refuses half a bot and an address that is none.
func (s TeamsSettings) Validate() error {
	var errs []error
	set := 0
	for _, value := range []string{s.TenantID, s.AppID, s.ClientSecret} {
		if value != "" {
			set++
		}
	}
	switch {
	case set != 0 && set != 3:
		errs = append(errs, fmt.Errorf("%w: teams.tenant_id, teams.app_id and teams.client_secret must be set together", ErrConfig))
	case set == 3:
		for name, value := range map[string]string{"tenant_id": s.TenantID, "app_id": s.AppID} {
			if !joining.IsID(value) {
				errs = append(errs, fmt.Errorf("%w: teams.%s must be an ID of Entra's, such as 11111111-1111-4111-8111-111111111111", ErrConfig, name))
			}
		}
	}
	if s.Cloud != string(joining.Commercial) && s.Cloud != string(joining.GCC) {
		errs = append(errs, fmt.Errorf("%w: teams.cloud must be COMMERCIAL or GCC", ErrConfig))
	}
	if u, ok := address(s.LoginURL); !ok || u.Path != "" {
		errs = append(errs, fmt.Errorf("%w: teams.login_url must be an origin, such as https://login.microsoftonline.com", ErrConfig))
	}
	if _, ok := address(s.MetadataURL); !ok {
		errs = append(errs, fmt.Errorf("%w: teams.metadata_url must be the address of an OpenID configuration", ErrConfig))
	}
	return errors.Join(errs...)
}

func address(value string) (*url.URL, bool) {
	u, err := url.Parse(value)
	return u, err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" && u.RawQuery == "" && u.User == nil
}

func (s TeamsSettings) credentials() *joining.Credentials {
	if s.AppID == "" {
		return nil
	}
	return &joining.Credentials{
		Tenant: strings.ToLower(s.TenantID), AppID: strings.ToLower(s.AppID), Secret: crypt.NewValue([]byte(s.ClientSecret)), Cloud: joining.Cloud(s.Cloud),
	}
}

func (s TeamsSettings) hosts() teams.Hosts {
	return teams.Hosts{Login: s.LoginURL, Metadata: s.MetadataURL}
}

// teamsDocs is where the answer to help sends a person.
const teamsDocs = "https://github.com/weaveplatform/infraweave/blob/main/docs/implementation/teams.md"

// TeamsInboundPattern is the route beside the API that Teams calls.
const TeamsInboundPattern = joining.InboundPattern
