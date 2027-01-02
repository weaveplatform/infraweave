package stackshttp

import (
	"encoding/json"
	"testing"

	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// TestUnitOutputViewsEncodeAsTheAPIAnswers encodes a visible output's value
// as the JSON of the tool's value, in a string, and leaves out a missing
// description and a sensitive output's value rather than answering null.
func TestUnitOutputViewsEncodeAsTheAPIAnswers(t *testing.T) {
	got, err := json.Marshal(outputViews([]stacksapi.Output{
		{Name: "proof", Value: json.RawMessage(`"visible-642"`)},
		{Name: "secret", Description: "kept", Sensitive: true, Value: json.RawMessage(`"hidden"`)},
	}))
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"id":"proof","sensitive":false,"value":"\"visible-642\""},` +
		`{"description":"kept","id":"secret","sensitive":true}]`
	if string(got) != want {
		t.Errorf("outputs encode as %s, want %s", got, want)
	}
}
