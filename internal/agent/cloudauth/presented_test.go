package cloudauth

import (
	"encoding/base64"
	"testing"
)

func TestUnitATokenIsDescribedByNoSubjectOrTenant(t *testing.T) {
	jwt := func(payload string) string {
		return "header." + base64.RawURLEncoding.EncodeToString([]byte(payload)) + ".signature"
	}
	for _, c := range []struct {
		name, token string
		want        *Presented
	}{
		{"one audience", jwt(`{"iss":"https://i.example","aud":"a","sub":"private","tid":"private"}`), &Presented{Issuer: "https://i.example", Audience: "a", Asked: "asked"}},
		{
			"a version and an authorized party", jwt(`{"iss":"https://i.example","aud":"a","azp":"p","ver":"2.0"}`),
			&Presented{Issuer: "https://i.example", Audience: "a", AuthorizedParty: "p", Version: "2.0", Asked: "asked"},
		},
		{"several audiences", jwt(`{"iss":"https://i.example","aud":["a","b"]}`), &Presented{Issuer: "https://i.example", Audience: "a b", Asked: "asked"}},
		{"no claims", jwt(`{}`), &Presented{Asked: "asked"}},
		{"an opaque token", "ya29.opaque", nil},
		{"a payload that is not base64", "a.%.c", nil},
		{"a payload that is not JSON", jwt("no"), nil},
	} {
		got := presented(c.token, "asked")
		if (got == nil) != (c.want == nil) || got != nil && *got != *c.want {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}
