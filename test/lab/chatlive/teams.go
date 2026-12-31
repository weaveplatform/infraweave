package chatlive

import (
	"archive/zip"
	"bytes"
	_ "embed" // the test app's package
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// The files of the test's Teams app: infraweave's own, and leave to read and
// change the channels of the one team it is in.
var (
	//go:embed teams-app-manifest.json
	teamsManifest string
	//go:embed teams-app-color.png
	teamsColor []byte
	//go:embed teams-app-outline.png
	teamsOutline []byte
)

// teamsApp is where the manifest names the bot's app.
const teamsApp = "{app}"

// TeamsPermissions are what the test's Teams app may do in the team it is in.
func TeamsPermissions() []string {
	var m struct {
		Authorization struct {
			Permissions struct {
				ResourceSpecific []struct {
					Name string `json:"name"`
				} `json:"resourceSpecific"`
			} `json:"permissions"`
		} `json:"authorization"`
	}
	if err := json.Unmarshal([]byte(teamsManifest), &m); err != nil {
		panic(err) // the embedded manifest is this package's own
	}
	out := make([]string, 0, 4)
	for _, p := range m.Authorization.Permissions.ResourceSpecific {
		out = append(out, p.Name)
	}
	return out
}

// ErrTeamsApp is returned for an app that is not named by its ID in Entra.
var ErrTeamsApp = errors.New("the Teams bot's app is named by its application ID, a UUID")

var entraID = regexp.MustCompile(`^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$`)

// TeamsAppPackage is the ZIP file a maintainer publishes to the organisation's
// app list, for the bot whose app in Entra is app.
//
// ref: https://learn.microsoft.com/en-us/microsoftteams/platform/concepts/build-and-test/apps-package
func TeamsAppPackage(app string) ([]byte, error) {
	if !entraID.MatchString(app) {
		return nil, ErrTeamsApp
	}
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, f := range []struct {
		name string
		body []byte
	}{
		{"manifest.json", []byte(strings.ReplaceAll(teamsManifest, teamsApp, app))},
		{"color.png", teamsColor},
		{"outline.png", teamsOutline},
	} {
		w, err := z.Create(f.name)
		if err == nil {
			_, err = w.Write(f.body)
		}
		if err != nil {
			return nil, fmt.Errorf("pack %s: %w", f.name, err)
		}
	}
	if err := z.Close(); err != nil {
		return nil, fmt.Errorf("pack the Teams app: %w", err)
	}
	return out.Bytes(), nil
}
