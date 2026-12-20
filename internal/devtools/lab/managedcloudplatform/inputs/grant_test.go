package inputs_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/weaveplatform/infraweave/internal/devtools/lab/managedcloudplatform/inputs"
)

// grantClient is a made-up client ID of azure's grant principal.
const grantClient = "00000000-0000-0000-0000-000000000007"

func TestUnitTheGrantPrincipalIsAzuresAloneAndHeldToItsForm(t *testing.T) {
	v := withLauncher(t, inputs.CloudAzure, func(v map[string]any) { v["grantPrincipal"] = map[string]any{"clientId": grantClient} })
	c, err := inputs.Parse(encode(t, v), inputs.CloudAzure, true, keys)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := (inputs.Clouds{inputs.CloudAzure: c}).GrantClientID(); err != nil || got != grantClient {
		t.Errorf("GrantClientID = %q, %v", got, err)
	}
	if _, err := (inputs.Clouds{}).GrantClientID(); !errors.Is(err, inputs.ErrInputs) || !strings.Contains(err.Error(), "grantPrincipal.clientId") {
		t.Errorf("no grant principal: %v", err)
	}
	for name, c := range map[string]struct {
		cloud string
		value any
		want  string
	}{
		"a malformed client ID": {inputs.CloudAzure, map[string]any{"clientId": "grant"}, "grantPrincipal.clientId is malformed"},
		"another field":         {inputs.CloudAzure, map[string]any{"objectId": grantClient}, "grantPrincipal.objectId is not a field of grantPrincipal"},
		"on aws":                {inputs.CloudAWS, map[string]any{"clientId": grantClient}, "grantPrincipal is for the azure inputs alone"},
		"on gcp":                {inputs.CloudGCP, map[string]any{"clientId": grantClient}, "grantPrincipal is for the azure inputs alone"},
	} {
		v := withLauncher(t, c.cloud, func(v map[string]any) { v["grantPrincipal"] = c.value })
		_, err := inputs.Parse(encode(t, v), c.cloud, true, keys)
		if !errors.Is(err, inputs.ErrInputs) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v, want %q", name, err, c.want)
		}
		if err != nil && strings.Contains(err.Error(), grantClient) {
			t.Errorf("%s: the error prints the client ID: %v", name, err)
		}
	}
}
