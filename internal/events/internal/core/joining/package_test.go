package joining_test

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"image/png"
	"io"
	"regexp"
	"slices"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/joining"
	"github.com/weaveplatform/infraweave/test/repofiles"
)

// unread is a pattern Go can't read, which nothing passes. Microsoft's schema has
// one, for the name of an Excel file.
type unread string

func (unread) MatchString(string) bool { return false }
func (u unread) String() string        { return string(u) }

// opened are the files of the app package.
func opened(t *testing.T, raw []byte) map[string][]byte {
	t.Helper()
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range z.File {
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		if out[f.Name], err = io.ReadAll(r); err != nil {
			t.Fatal(err)
		}
	}
	return out
}

func TestUnitTheAppPackagePassesMicrosoftsSchema(t *testing.T) {
	raw, err := repofiles.Read(t, "internal/events/internal/core/joining/testdata/MicrosoftTeams.v1.25.schema.json")
	if err != nil {
		t.Fatal(err)
	}
	published, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	c := jsonschema.NewCompiler()
	c.UseRegexpEngine(func(pattern string) (jsonschema.Regexp, error) {
		if compiled, err := regexp.Compile(pattern); err == nil {
			return compiled, nil
		}
		return unread(pattern), nil
	})
	if err := c.AddResource("manifest.json", published); err != nil {
		t.Fatal(err)
	}
	schema, err := c.Compile("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	w, p := open(true), admin()
	w.mine(t, p)
	for bot, account := range map[string]joining.Input{shared: {}, mine: own()} {
		who := admin()
		if account.AppID != "" {
			who = p
		}
		packed, err := w.svc.Package(t.Context(), who.AccountID)
		if err != nil {
			t.Fatal(err)
		}
		files := opened(t, packed)
		manifest, err := jsonschema.UnmarshalJSON(bytes.NewReader(files["manifest.json"]))
		if err != nil {
			t.Fatal(err)
		}
		if err := schema.Validate(manifest); err != nil {
			t.Errorf("the manifest does not pass: %v", err)
		}
		//nolint:tagliatelle // Microsoft's names
		var m struct {
			Version string            `json:"version"`
			Domains []string          `json:"validDomains"`
			Icons   map[string]string `json:"icons"`
			Bots    []struct {
				ID       string   `json:"botId"`
				Scopes   []string `json:"scopes"`
				Commands []struct {
					Commands []struct {
						Title string `json:"title"`
					} `json:"commands"`
				} `json:"commandLists"`
			} `json:"bots"`
		}
		if err := json.Unmarshal(files["manifest.json"], &m); err != nil {
			t.Fatal(err)
		}
		if len(m.Bots) != 1 || m.Bots[0].ID != bot || !slices.Equal(m.Bots[0].Scopes, []string{"team"}) || !slices.Equal(m.Domains, []string{"iw.example.com"}) ||
			m.Version != "1.2.3" {
			t.Errorf("the manifest is for %+v at %v, version %s", m.Bots, m.Domains, m.Version)
		}
		commands := make([]string, 0, 4)
		for _, one := range m.Bots[0].Commands[0].Commands {
			commands = append(commands, one.Title)
		}
		if !slices.Equal(commands, []string{"help", "subscribe", "unsubscribe", "trigger"}) {
			t.Errorf("the commands are %v", commands)
		}
		for icon, side := range map[string]int{"color": 192, "outline": 32} {
			drawn, err := png.Decode(bytes.NewReader(files[m.Icons[icon]]))
			if err != nil {
				t.Fatalf("the icon %s: %v", icon, err)
			}
			if b := drawn.Bounds(); b.Dx() != side || b.Dy() != side {
				t.Errorf("the icon %s is %v", icon, b)
			}
			if _, _, _, a := drawn.At(0, 0).RGBA(); (a == 0) != (icon == "outline") {
				t.Errorf("the corner of the icon %s has the opacity %d", icon, a)
			}
		}
		if len(files) != 3 {
			t.Errorf("the package holds %d files", len(files))
		}
	}
}

func TestUnitAPackageNeedsABot(t *testing.T) {
	if _, err := open(false).svc.Package(t.Context(), admin().AccountID); !errors.Is(err, joining.ErrNoApp) {
		t.Errorf("Package without a bot: %v", err)
	}
}

func TestUnitThePackagesVersionIsTheServers(t *testing.T) {
	for version, want := range map[string]string{"devel": "0.0.1", "v2.10.3": "2.10.3", "1.4.0-rc.1+build": "1.4.0", "01.2.3": "0.0.1"} {
		if got := joining.ManifestVersion(version); got != want {
			t.Errorf("%s is packed as %s, want %s", version, got, want)
		}
	}
}
