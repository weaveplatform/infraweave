package app

import (
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3"

	"github.com/weaveplatform/infraweave/api"
)

// TestUnitRegistryDocumentDescribesEveryProtocolRoute checks that
// api/registry.openapi.yaml and the route table name the same protocol
// routes: every operation of the document has a route-table entry of its
// method and pattern, and every route-table entry of the discovery
// pattern or under /registry/ has an operation in the document.
//
// ref: decision 0014 § "Routes and packages"
func TestUnitRegistryDocumentDescribesEveryProtocolRoute(t *testing.T) {
	doc, err := openapi3.NewLoader().LoadFromData(api.Registry)
	if err != nil {
		t.Fatal(err)
	}
	ops := apiOperations()
	described := map[string]bool{}
	for path, item := range doc.Paths.Map() {
		for method := range item.Operations() {
			key := method + " " + path
			described[key] = true
			if _, ok := ops[key]; !ok {
				t.Errorf("the registry document describes %s, which the route table lacks", key)
			}
		}
	}
	for key := range ops {
		_, pattern, _ := strings.Cut(key, " ")
		if pattern != DiscoveryPattern && !strings.HasPrefix(pattern, "/registry/") {
			continue
		}
		if !described[key] {
			t.Errorf("the route table serves %s, which the registry document lacks", key)
		}
	}
	if !described["GET "+DiscoveryPattern] {
		t.Errorf("the registry document does not describe GET %s", DiscoveryPattern)
	}
}
