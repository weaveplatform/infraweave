package chatlive

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestUnitAScenarioChangesItsTeamThroughTheRelay(t *testing.T) {
	var got []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got = append(got, r.Method+" "+r.URL.Path+" "+string(body))
		answer := map[string]string{BotPath: `{"tenant":"t","app":"a","secret":"s"}`, ChannelsPath: `{"id":"19:c","name":"infraweave run fresh"}`}[r.URL.Path]
		if answer == "" {
			answer = "{}"
		}
		_, _ = io.WriteString(w, answer)
	}))
	defer s.Close()
	relay, ctx := New(s.URL), t.Context()
	if b, err := relay.Bot(ctx); err != nil || b != (Bot{Tenant: "t", App: "a", Secret: "s"}) {
		t.Errorf("Bot = %+v, %v", b, err)
	}
	if c, err := relay.CreateChannel(ctx, "fresh"); err != nil || c != (Channel{ID: "19:c", Name: "infraweave run fresh"}) {
		t.Errorf("CreateChannel = %+v, %v", c, err)
	}
	if err := errors.Join(relay.Attach(ctx, "http://127.0.0.1:1/x"), relay.AddApp(ctx), relay.RemoveApp(ctx), relay.DeleteChannel(ctx, "19:c")); err != nil {
		t.Error(err)
	}
	want := []string{
		"GET /run/bot null", `POST /run/channels {"id":"","name":"fresh"}`, `PUT /run/server {"address":"http://127.0.0.1:1/x"}`,
		"PUT /run/app null", "DELETE /run/app null", `DELETE /run/channels {"id":"19:c","name":""}`,
	}
	if !slices.Equal(got, want) {
		t.Errorf("the relay was asked %q, want %q", got, want)
	}
}

func TestUnitTheTestTeamsAppIsPackedForOneBot(t *testing.T) {
	const app = "22222222-2222-4222-8222-222222222222"
	raw, err := TeamsAppPackage(app)
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	f, err := z.Open("manifest.json")
	if err != nil {
		t.Fatal(err)
	}
	manifest, err := io.ReadAll(f)
	if err != nil || !json.Valid(manifest) || strings.Contains(string(manifest), "{app}") || !strings.Contains(string(manifest), `"botId": "`+app+`"`) {
		t.Errorf("the manifest is %s, %v", manifest, err)
	}
	if !slices.Contains(TeamsPermissions(), "ChannelMessage.Read.Group") {
		t.Errorf("the test's app asks for %v", TeamsPermissions())
	}
	if _, err := TeamsAppPackage(`"`); !errors.Is(err, ErrTeamsApp) {
		t.Errorf("a package for no app = %v", err)
	}
}
