package app

import (
	"encoding/json"
	"mime/multipart"
	"testing"

	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
)

func TestUnitBodyOf(t *testing.T) {
	note := "hold"
	for name, c := range map[string]struct {
		request any
		want    string
	}{
		"a body":            {api.StackLockRequestObject{StackId: "infra", Body: &api.StackLockJSONRequestBody{Note: &note}}, `{"note":"hold"}`},
		"no body given":     {api.StackLockRequestObject{StackId: "infra"}, "null"},
		"no body to give":   {api.StackUnlockRequestObject{StackId: "infra"}, "null"},
		"an upload":         {struct{ Body *multipart.Reader }{new(multipart.Reader)}, "null"},
		"no request object": {nil, "null"},
	} {
		got, err := json.Marshal(bodyOf(c.request))
		if err != nil || string(got) != c.want {
			t.Errorf("%s = %s, %v; want %s", name, got, err, c.want)
		}
	}
}
