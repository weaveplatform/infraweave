//go:build labcoverage

package app

import (
	"net/http"
	"testing"

	"github.com/weaveplatform/infraweave/internal/app/config"
	"github.com/weaveplatform/infraweave/internal/platform/labcoverage"
)

func TestUnitLabSnapshotUsesTheOperatorCredential(t *testing.T) {
	t.Setenv("GOCOVERDIR", t.TempDir())
	cfg := config.Defaults().Server
	regular := API(discard(), cfg, memory(cfg), Domains{Auth: byAddress{}}, Platform{}, Blobs{})
	resp := request(t, regular, http.MethodGet, labcoverage.ServerPath)
	wantProblem(t, resp, http.StatusUnauthorized, "no valid credential")

	operator := API(discard(), cfg, memory(cfg), Domains{OperatorAuth: byAddress{}}, Platform{}, Blobs{})
	resp = request(t, operator, http.MethodGet, labcoverage.ServerPath)
	// The Go test executable initializes its coverage metadata on exit.
	if resp.Code != http.StatusInternalServerError || resp.Body.String() != "coverage snapshot failed\n" {
		t.Fatalf("operator request did not reach the lab snapshot handler: %d", resp.Code)
	}
}
