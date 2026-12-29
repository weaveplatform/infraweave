package assembly

import (
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
)

func TestUnitTeamsSettingsRefuseHalfABot(t *testing.T) {
	none := DefaultTeams()
	if err := none.Validate(); err != nil || none.credentials() != nil {
		t.Errorf("no bot at all: %v, %+v", err, none.credentials())
	}
	whole := none
	whole.TenantID, whole.AppID, whole.ClientSecret, whole.Cloud = "11111111-1111-4111-8111-111111111111", "AAAAAAAA-2222-4222-8222-222222222222", "client-secret", "GCC"
	if err := whole.Validate(); err != nil {
		t.Errorf("a bot: %v", err)
	}
	if c := whole.credentials(); c == nil || c.AppID != strings.ToLower(whole.AppID) || c.Cloud != joining.GCC || string(c.Secret.Reveal()) != "client-secret" {
		t.Errorf("the bot's credentials are %+v", c)
	}
	for name, tc := range map[string]struct {
		change func(*TeamsSettings)
		want   string
	}{
		"no secret":                {func(s *TeamsSettings) { s.ClientSecret = "" }, "teams.client_secret must be set together"},
		"a tenant's name":          {func(s *TeamsSettings) { s.TenantID = "example.com" }, "teams.tenant_id must be an ID"},
		"an app's name":            {func(s *TeamsSettings) { s.AppID = "infraweave" }, "teams.app_id must be an ID"},
		"another cloud":            {func(s *TeamsSettings) { s.Cloud = "GCCHIGH" }, "teams.cloud must be"},
		"a login with a path":      {func(s *TeamsSettings) { s.LoginURL = "https://login.example.com/common" }, "teams.login_url must be an origin"},
		"no address of the keys":   {func(s *TeamsSettings) { s.MetadataURL = "" }, "teams.metadata_url must be"},
		"another scheme for these": {func(s *TeamsSettings) { s.MetadataURL = "ftp://keys.example.com/x" }, "teams.metadata_url must be"},
	} {
		s := whole
		tc.change(&s)
		if err := s.Validate(); !errors.Is(err, ErrConfig) || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "client-secret") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
