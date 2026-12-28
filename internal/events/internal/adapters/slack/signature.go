package slack

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/crypt"
)

// ErrSignature is a request that the app's own Slack did not send just now.
var ErrSignature = errors.New("the request does not carry the Slack app's current signature")

// tolerance is how far a request's timestamp may be from the clock. It bounds
// how long a request that someone recorded can be sent again.
//
// ref: decision 0015 § "Slack, Teams and pull requests"
const tolerance = 5 * time.Minute

// Verify checks that secret signs body, exactly as it was received, and the
// timestamp beside it, and that the timestamp is of now.
func Verify(secret crypt.Value, header http.Header, body []byte, now time.Time) error {
	// Anyone can sign with an empty secret.
	if len(secret.Reveal()) == 0 {
		return ErrSignature
	}
	timestamp := header.Get("X-Slack-Request-Timestamp")
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return ErrSignature
	}
	if age := now.Unix() - seconds; age > int64(tolerance.Seconds()) || age < -int64(tolerance.Seconds()) {
		return ErrSignature
	}
	mac := hmac.New(sha256.New, secret.Reveal())
	mac.Write([]byte("v0:" + timestamp + ":"))
	mac.Write(body)
	if !hmac.Equal([]byte("v0="+hex.EncodeToString(mac.Sum(nil))), []byte(header.Get("X-Slack-Signature"))) {
		return ErrSignature
	}
	return nil
}
