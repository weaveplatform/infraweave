package joining

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"net/url"
	"regexp"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

type (
	object = map[string]any
	list   = []any
)

// schemaVersion is that of the manifest: the first with
// supportsChannelFeatures, which lets a team's owner add the bot to a shared or
// private channel as well.
const schemaVersion = "1.25"

// The files of the app package beside its manifest.
const (
	colourIcon  = "color.png"
	outlineIcon = "outline.png"
)

// project is where the pages are that Microsoft asks every app for.
const project = "https://github.com/weaveplatform/infraweave"

// commands are those a person is offered after a mention of the bot.
var commands = list{
	object{"title": "help", "description": "Show what infraweave can do in this channel"},
	object{"title": "subscribe", "description": "Show a stack's runs in this channel: subscribe <stack>"},
	object{"title": "unsubscribe", "description": "Stop showing a stack's runs in this channel: unsubscribe <stack>"},
	object{"title": "trigger", "description": "Trigger a tracked run of a stack: trigger <stack>"},
}

// Package is the ZIP file an admin uploads to Teams for the bot account uses,
// ErrNoApp without one. It names the bot and this server and holds no secret.
//
// ref: https://learn.microsoft.com/en-us/microsoftteams/platform/concepts/build-and-test/apps-package
func (s *Service) Package(ctx context.Context, account kernel.AccountID) ([]byte, error) {
	app, err := s.app(ctx, account)
	if err != nil {
		return nil, err
	}
	public, err := url.Parse(s.d.Public)
	if err != nil {
		return nil, fmt.Errorf("parse this server's address: %w", err)
	}
	host := public.Hostname()
	manifest, err := json.MarshalIndent(object{
		"$schema":         "https://developer.microsoft.com/json-schemas/teams/v" + schemaVersion + "/MicrosoftTeams.schema.json",
		"manifestVersion": schemaVersion, "version": ManifestVersion(s.d.Version), "id": app.AppID,
		"developer": object{"name": "infraweave", "websiteUrl": project, "privacyUrl": project, "termsOfUseUrl": project + "/blob/main/LICENSE"},
		"name":      object{"short": "infraweave", "full": cut("infraweave at "+host, 100)},
		"description": object{
			"short": "Follow and act on infrastructure runs",
			"full":  "Shows the runs of the infraweave server " + host + " in the channels that follow them, where people can confirm, discard and trigger runs.",
		},
		"icons": object{"color": colourIcon, "outline": outlineIcon}, "accentColor": "#1F2A44",
		"bots": list{object{
			"botId": app.AppID, "scopes": list{"team"},
			"commandLists": list{object{"scopes": list{"team"}, "commands": commands}},
		}},
		"validDomains": list{host}, "supportsChannelFeatures": "tier1",
	}, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode the Teams app manifest: %w", err)
	}
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, file := range []struct {
		name string
		body []byte
	}{{"manifest.json", manifest}, {colourIcon, icon(192, accent)}, {outlineIcon, icon(32, color.Transparent)}} {
		w, err := z.Create(file.name)
		if err == nil {
			_, err = w.Write(file.body)
		}
		if err != nil {
			return nil, fmt.Errorf("pack %s: %w", file.name, err)
		}
	}
	if err := z.Close(); err != nil {
		return nil, fmt.Errorf("pack the Teams app: %w", err)
	}
	return out.Bytes(), nil
}

func cut(s string, longest int) string { return s[:min(len(s), longest)] }

var release = regexp.MustCompile(`^v?((?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*)\.(?:0|[1-9][0-9]*))(?:[-+]|$)`)

// ManifestVersion is version as Microsoft takes one: three numbers and nothing
// more. A build that is no release counts as older than each of them.
func ManifestVersion(version string) string {
	if found := release.FindStringSubmatch(version); found != nil {
		return found[1]
	}
	return "0.0.1"
}

var accent = color.RGBA{R: 0x1F, G: 0x2A, B: 0x44, A: 0xFF}

// icon draws two threads crossing two others, white on ground, in a square of
// side pixels.
func icon(side int, ground color.Color) []byte {
	img := image.NewRGBA(image.Rect(0, 0, side, side))
	draw.Draw(img, img.Bounds(), image.NewUniform(ground), image.Point{}, draw.Src)
	// The square is 16 units wide.
	fill := func(c color.Color, x0, y0, x1, y1 int) {
		unit := side / 16
		draw.Draw(img, image.Rect(x0*unit, y0*unit, x1*unit, y1*unit), image.NewUniform(c), image.Point{}, draw.Src)
	}
	for _, at := range []int{4, 10} {
		fill(color.White, at, 2, at+2, 14)
		fill(color.White, 2, at, 14, at+2)
	}
	// Where a thread passes under another, it stops short of it.
	for _, under := range [][2]int{{4, 4}, {10, 10}} {
		fill(ground, under[0]-1, under[1], under[0], under[1]+2)
		fill(ground, under[0]+2, under[1], under[0]+3, under[1]+2)
	}
	for _, under := range [][2]int{{10, 4}, {4, 10}} {
		fill(ground, under[0], under[1]-1, under[0]+2, under[1])
		fill(ground, under[0], under[1]+2, under[0]+2, under[1]+3)
	}
	var out bytes.Buffer
	_ = png.Encode(&out, img) // a buffer takes every write
	return out.Bytes()
}
