package app

import (
	"encoding/json"
	"maps"
	"net/http"
	"strings"
)

// DiscoveryPattern is the route of Terraform's service discovery
// document, which Terraform and OpenTofu read before any other call to a
// registry host.
//
// ref: decision 0014 § "Host and discovery"
const DiscoveryPattern = "/.well-known/terraform.json"

// discovery answers the service discovery document: each entry of
// services, a protocol's name and its path on the listener, as an absolute
// URL under publicURL. It sets Cache-Control itself, over the no-store
// every answer carries, since Terraform expects no-cache, no-store.
//
// ref: decision 0014 § "Host and discovery"
func discovery(publicURL string, services ...map[string]string) http.HandlerFunc {
	base := strings.TrimSuffix(publicURL, "/")
	doc := map[string]string{}
	for _, s := range services {
		for name, path := range maps.All(s) {
			doc[name] = base + path
		}
	}
	// A map of strings always marshals.
	body, _ := json.Marshal(doc)
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-cache, no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(body)
	}
}
