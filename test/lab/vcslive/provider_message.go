package vcslive

import (
	"encoding/json"
	"io"
	"maps"
	"slices"
	"strings"
)

const (
	// messageLimit bounds the provider's words a failure keeps.
	messageLimit = 1000
	// answerLimit bounds how much of a refusal is read for them.
	answerLimit = 1 << 20
)

// providerMessage is what a provider's API says in a refusal's body: its
// message and error codes, in the fields its error form documents, on one
// line of at most messageLimit bytes with the credential replaced. Any
// other field, and a page that is no API answer, stays out.
// ref: https://docs.github.com/en/rest/using-the-rest-api/troubleshooting-the-rest-api#validation-failed
// ref: https://docs.gitlab.com/api/rest/troubleshooting/
// ref: https://developer.atlassian.com/cloud/bitbucket/rest/intro/#standardized-error-responses
// ref: https://developer.atlassian.com/server/bitbucket/rest/v1000/intro/#errors-and-validation
func providerMessage(body io.Reader, credential string) string {
	var answer map[string]any
	if json.NewDecoder(io.LimitReader(body, answerLimit)).Decode(&answer) != nil {
		return "the answer is not the API's JSON"
	}
	var parts []string
	for _, field := range []string{"message", "error", "error_description", "typeKey"} {
		parts = append(parts, words(answer[field])...)
	}
	reported, _ := answer["errors"].([]any)
	for _, e := range reported {
		if named, ok := e.(map[string]any); ok {
			e = []any{named["resource"], named["field"], named["code"], named["message"], named["exceptionName"]}
		}
		if said := words(e); len(said) > 0 {
			parts = append(parts, "["+strings.Join(said, " ")+"]")
		}
	}
	text := strings.Join(strings.Fields(strings.Join(parts, " ")), " ")
	if text == "" {
		return "the answer has no error message"
	}
	if credential != "" {
		text = strings.ReplaceAll(text, credential, "[token]")
	}
	if len(text) > messageLimit {
		text = strings.ToValidUTF8(text[:messageLimit], "")
	}
	return text
}

// words are the strings of a message, which GitLab also gives as a list or
// by field and Bitbucket Cloud as an object of a message and its detail.
func words(v any) []string {
	switch v := v.(type) {
	case string:
		return []string{v}
	case []any:
		var out []string
		for _, e := range v {
			out = append(out, words(e)...)
		}
		return out
	case map[string]any:
		if _, standard := v["message"]; standard {
			return append(words(v["message"]), words(v["detail"])...)
		}
		var out []string
		for _, key := range slices.Sorted(maps.Keys(v)) {
			out = append(append(out, key), words(v[key])...)
		}
		return out
	default:
		return nil
	}
}
