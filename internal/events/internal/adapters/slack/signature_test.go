package slack_test

import (
	"crypto/fips140"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/adapters/slack"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
)

// The request Slack publishes as an example of its signature.
//
// ref: https://docs.slack.dev/authentication/verifying-requests-from-slack
const (
	exampleSecret    = "8f742231b10e8888abcd99yyyzzz85a5"
	exampleTimestamp = "1531420618"
	exampleSignature = "v0=a2114d57b48eac39b9ad189dd8316235a7b4a8d21a10bd27519666489c69b503"
	exampleBody      = "token=xyzz0WbapA4vBCDEFasx0q6G&team_id=T1DC2JH3J&team_domain=testteamnow&channel_id=G8PSS9T3V" +
		"&channel_name=foobar&user_id=U2CERLKJA&user_name=roadrunner&command=%2Fwebhook-collect&text=" +
		"&response_url=https%3A%2F%2Fhooks.slack.com%2Fcommands%2FT1DC2JH3J%2F397700885554%2F96rGlfmibIGlgcZRskXaIFfN" +
		"&trigger_id=398738663015.47445629121.803a0bc887a14d10d2c447fce8b6703c"
)

func header(timestamp, signature string) http.Header {
	h := http.Header{}
	h.Set("X-Slack-Request-Timestamp", timestamp)
	h.Set("X-Slack-Signature", signature)
	return h
}

func sign(secret, timestamp, body string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte("v0:" + timestamp + ":" + body))
	return "v0=" + hex.EncodeToString(mac.Sum(nil))
}

func TestUnitSignatureAcceptsTheExampleSlackPublishes(t *testing.T) {
	now := time.Unix(1531420618, 0)
	if err := slack.Verify(crypt.NewValue([]byte(exampleSecret)), header(exampleTimestamp, exampleSignature), []byte(exampleBody), now); err != nil {
		t.Errorf("Slack's own example is refused: %v", err)
	}
}

func TestUnitSignatureRefusesWhatSlackDidNotSendNow(t *testing.T) {
	const secret, body = "one-signing-secret", "text=help"
	now := time.Unix(1_800_000_000, 0)
	at := strconv.FormatInt(now.Unix(), 10)
	stale := strconv.FormatInt(now.Add(-301*time.Second).Unix(), 10)
	early := strconv.FormatInt(now.Add(301*time.Second).Unix(), 10)
	edge := strconv.FormatInt(now.Add(-300*time.Second).Unix(), 10)
	for name, tc := range map[string]struct {
		header http.Header
		body   string
		want   bool
	}{
		"signed now":                    {header(at, sign(secret, at, body)), body, true},
		"five minutes old":              {header(edge, sign(secret, edge, body)), body, true},
		"older than five minutes":       {header(stale, sign(secret, stale, body)), body, false},
		"more than five minutes ahead":  {header(early, sign(secret, early, body)), body, false},
		"signed with another secret":    {header(at, sign("another-signing-secret", at, body)), body, false},
		"another body":                  {header(at, sign(secret, at, body)), "text=trigger", false},
		"another timestamp than signed": {header(edge, sign(secret, at, body)), body, false},
		"no signature":                  {header(at, ""), body, false},
		"no timestamp":                  {header("", sign(secret, "", body)), body, false},
		"a timestamp that is no number": {header("now", sign(secret, "now", body)), body, false},
		"another version":               {header(at, "v1"+sign(secret, at, body)[2:]), body, false},
	} {
		t.Run(name, func(t *testing.T) {
			err := slack.Verify(crypt.NewValue([]byte(secret)), tc.header, []byte(tc.body), now)
			if (err == nil) != tc.want || err != nil && !errors.Is(err, slack.ErrSignature) {
				t.Errorf("Verify = %v", err)
			}
		})
	}
}

func TestUnitSignatureRefusesAnAppWithoutASecret(t *testing.T) {
	if fips140.Enforced() {
		t.Skip("nobody can sign with an empty key in this mode")
	}
	now := time.Unix(1_800_000_000, 0)
	at := strconv.FormatInt(now.Unix(), 10)
	if err := slack.Verify(crypt.NewValue(nil), header(at, sign("", at, "")), nil, now); !errors.Is(err, slack.ErrSignature) {
		t.Errorf("a request signed with an empty secret: %v", err)
	}
}
