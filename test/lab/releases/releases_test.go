package releases

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestUnitEachIndexListsARelease(t *testing.T) {
	section := Serve(t)
	if len(section) != 3 {
		t.Fatalf("the section is %v", section)
	}
	for name, address := range section {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, address.(string), http.NoBody) //nolint:forcetypeassert // Serve's own
		if err != nil {
			t.Fatal(err)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var body any
		err = json.NewDecoder(res.Body).Decode(&body)
		_ = res.Body.Close()
		if err != nil || res.StatusCode != http.StatusOK || body == nil {
			t.Errorf("%s answered %d %v, %v", name, res.StatusCode, body, err)
		}
	}
}
