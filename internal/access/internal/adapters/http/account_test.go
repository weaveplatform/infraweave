package http

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/access/internal/core/account"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
)

// TestUnitAccountReads checks that each read answers the caller's account,
// and that each refuses a request without a credential.
func TestUnitAccountReads(t *testing.T) {
	w := newWorld(t)
	me := "Bearer " + w.exchange(t).Jwt
	for path, want := range map[string]string{
		"/id":   w.acct.String(),
		"/name": "Acme",
		"/type": "ORG",
	} {
		rec := w.do(t, http.MethodGet, path, me, "")
		var got string
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || rec.Code != http.StatusOK ||
			got != want {
			t.Errorf("%s = %d %s, want %q", path, rec.Code, rec.Body, want)
		}
		wantUnauthenticated(t, w.do(t, http.MethodGet, path, "", ""), true)
	}
}

// stampedBuild is the build of the test world's server, a preview release
// as a published image is stamped.
var stampedBuild = Build{Version: "0.0.0-main.0123456789ab", Commit: "0123456789abcdef0123456789abcdef01234567", BuildDate: "2026-12-21T09:00:00Z"}

// TestUnitTheServerVersionAnswersAKeyHolderTheStampedBuild checks that an
// API key's token reads the build the server runs, and that a request
// without a credential learns nothing of it.
func TestUnitTheServerVersionAnswersAKeyHolderTheStampedBuild(t *testing.T) {
	w := newWorld(t)
	rec := w.do(t, http.MethodGet, "/version", "Bearer "+w.exchange(t).Jwt, "")
	if got := decode[api.ServerVersion](t, rec); rec.Code != http.StatusOK ||
		got != (api.ServerVersion{Version: stampedBuild.Version, Commit: stampedBuild.Commit, BuildDate: stampedBuild.BuildDate}) {
		t.Errorf("/version = %d %s, want the stamped build", rec.Code, rec.Body)
	}
	unauthenticated := w.do(t, http.MethodGet, "/version", "", "")
	wantUnauthenticated(t, unauthenticated, true)
	if strings.Contains(unauthenticated.Body.String(), stampedBuild.Version) {
		t.Errorf("an unauthenticated read learned the version: %s", unauthenticated.Body)
	}
}

// TestUnitAccountNameStore checks that name passes the store's error on:
// 503 while the database is down, and 500 for an account the store lacks,
// which no live credential names.
func TestUnitAccountNameStore(t *testing.T) {
	w := newWorld(t)
	me := "Bearer " + w.exchange(t).Jwt
	w.do(t, http.MethodGet, "/viewer", me, "")
	w.st.down = true
	if rec := w.do(t, http.MethodGet, "/name", me, ""); rec.Code != http.StatusServiceUnavailable {
		t.Errorf("down: %d %s", rec.Code, rec.Body)
	}
	w.st.down = false
	w.st.accounts = map[kernel.AccountID]account.Account{}
	if rec := w.do(t, http.MethodGet, "/name", me, ""); rec.Code != http.StatusInternalServerError {
		t.Errorf("no account: %d %s", rec.Code, rec.Body)
	}
}
