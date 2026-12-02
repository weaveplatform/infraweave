package githubapp

import (
	"errors"
	"fmt"
)

// The variables through which the GitHub lab names the dedicated App's
// key, the readiness its operator recorded after the one-time setup, and
// the hook configuration the App is parked on between runs.
const (
	EnvAppID     = "LAB_GITHUB_APP_ID"
	EnvAppKey    = "LAB_GITHUB_APP_PRIVATE_KEY" //nolint:gosec // a variable's name
	EnvReady     = "INFRAWEAVE_LAB_GITHUB_READY"
	EnvParkedURL = "INFRAWEAVE_LAB_GITHUB_PARKED_URL"
)

// ErrNotReady is returned when the dedicated App cannot serve a lab run;
// the error names the variable at fault, never its value.
var ErrNotReady = errors.New("the GitHub App is not ready")

// Check reports whether the dedicated App is ready for a lab run, reading
// its variables through getenv and making no API call: the key parses, the
// recorded readiness matches it, and the parked hook configuration is
// valid.
func Check(getenv func(string) string) error {
	for _, name := range []string{EnvAppID, EnvAppKey, EnvReady, EnvParkedURL} {
		if getenv(name) == "" {
			return fmt.Errorf("%w: %s is not set", ErrNotReady, name)
		}
	}
	key, err := DeriveAppKey(getenv(EnvAppID), []byte(getenv(EnvAppKey)))
	if err != nil {
		return fmt.Errorf("%w: %s and %s are not a valid App key: %w", ErrNotReady, EnvAppID, EnvAppKey, err)
	}
	if getenv(EnvReady) != key.Readiness {
		return fmt.Errorf("%w: %s does not match the App key, so the App's setup is stale: run app secret and configure the App again", ErrNotReady, EnvReady)
	}
	if _, err := ParkingConfig(getenv(EnvParkedURL)); err != nil {
		return fmt.Errorf("%w: %s is not an https URL without credentials, query or fragment: %w", ErrNotReady, EnvParkedURL, err)
	}
	return nil
}
