package cloudauth

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestUnitATokenIsDescribedByItsIssuerAndAudienceAlone(t *testing.T) {
	jwt := func(payload string) string {
		return "header." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".signature"
	}
	for _, c := range []struct {
		name, token string
		want        *Presented
	}{
		{"one audience", jwt(`{"iss":"https://i.example","aud":"a","sub":"private"}`), &Presented{"https://i.example", "a", "asked"}},
		{"several audiences", jwt(`{"iss":"https://i.example","aud":["a","b"]}`), &Presented{"https://i.example", "a b", "asked"}},
		{"no claims", jwt(`{}`), &Presented{"", "", "asked"}},
		{"an opaque token", "ya29.opaque", nil},
		{"a payload that is not base64", "a.%.c", nil},
		{"a payload that is not JSON", jwt("no"), nil},
	} {
		got := presented(c.token, "asked")
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
	if got := oneLine("a\n b\x00" + strings.Repeat("é", detailLimit)); len(got) > detailLimit || !strings.HasPrefix(got, "a b é") {
		t.Errorf("oneLine = %q", got)
	}
}
