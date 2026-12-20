package managedcloudplatform_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform"
	"github.com/weaveplatform/infraweave/internal/devtools/lab/tunnel"
)

// The zone check asks public DNS-over-HTTPS resolvers for the zone's name
// servers, never the runner's resolver, whose proxy may not forward NS
// queries: a delegated zone passes, and a zone that does not exist or has
// no name server fails naming the zone.
func TestUnitPreflightAsksPublicResolversForTheZonesNameServers(t *testing.T) {
	var answer string
	r := chi.NewRouter()
	r.Get("/dns-query", func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Query().Get("type") != "NS" || req.URL.Query().Get("name") != labZone {
			http.Error(w, "unexpected query", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, answer)
	})
	s := httptest.NewServer(r)
	t.Cleanup(s.Close)
	l := newLab(t)
	l.platform.Resolver = managedcloudplatform.PublicNameServers{Resolvers: []tunnel.DoH{
		{Label: "Resolver A", Endpoint: s.URL + "/dns-query"}, {Label: "Resolver B", Endpoint: s.URL + "/dns-query"},
	}}
	for _, c := range []struct{ name, answer, want string }{
		{"a delegated zone", `{"Status":0,"Answer":[{"type":2,"data":"ns-1.awsdns-01.org."}]}`, managedcloudplatform.OK},
		{"a zone that does not exist", `{"Status":3}`, "the DNS zone " + labZone + " does not resolve: Resolver A answered NXDOMAIN"},
		{"a zone without name servers", `{"Status":0}`, "the DNS zone " + labZone + " has no name server: Resolver A answered NOERROR with no name server"},
		{"a resolver that does not answer", `<html>`, "the DNS zone " + labZone + " does not resolve: Resolver A's answer"},
	} {
		answer = c.answer
		if rv := l.review(t); !strings.HasPrefix(rv.Zone, c.want) {
			t.Errorf("%s: zone = %q, want it to start %q", c.name, rv.Zone, c.want)
		}
	}
}
