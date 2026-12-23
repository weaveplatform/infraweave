package app

import (
	"encoding/json"
	"maps"
	"net/http"
	"strings"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
)

// DiscoveryPattern is the route of Terraform's service discovery
// document, which Terraform and OpenTofu read before any other call to a
// registry host.
//
// ref: decision 0014 § "Host and discovery"
const DiscoveryPattern = "/.well-known/terraform.json"

// discovery answers the service discovery document: each login service of
// logins, by its name, with its endpoints as absolute URLs under
// publicURL, and each entry of services, a protocol's name and its path on
// the listener, as an absolute URL under publicURL. It sets Cache-Control
// itself, over the no-store every answer carries, since Terraform expects
// no-cache, no-store.
//
// ref: decision 0014 § "Host and discovery"
func discovery(publicURL string, logins map[string]accessapi.LoginService, services ...map[string]string) http.HandlerFunc {
	base := strings.TrimSuffix(publicURL, "/")
	doc := map[string]any{}
	for name, l := range maps.All(logins) {
		l.Authz, l.Token = base+l.Authz, base+l.Token
		doc[name] = l
	}
	for _, s := range services {
		for name, path := range maps.All(s) {
			doc[name] = base + path
		}
	}
	// Strings and a struct of strings always marshal.
	body, _ := json.Marshal(doc) //nolint:errchkjson // as above
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-cache, no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	}
}
