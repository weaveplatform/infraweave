package teams

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/weaveplatform/infraweave/internal/platform/httpkit/client"
)

// Hosts are Microsoft's addresses, which only the installation's settings
// name: Login gives a bot its token, and Metadata leads to the keys that
// Microsoft signs its requests with. The bot API's address comes with each
// request instead, vouched for by its token.
type Hosts struct{ Login, Metadata string }

// What Microsoft's token of a request from Teams says.
//
// ref: https://learn.microsoft.com/en-us/azure/bot-service/rest-api/bot-framework-rest-connector-authentication
const (
	issuer = "https://api.botframework.com"
	// service is Teams among the services that a bot can be reached through.
	// Another one enabled on the same bot could claim any person and tenant.
	service = "msteams"
	// skew is how much Microsoft's clock may differ from this server's.
	skew = 5 * time.Minute
)

// The refusals of a request.
var (
	// ErrToken reports a request without a token that Microsoft made for the
	// bot.
	ErrToken = errors.New("the token of the request is not accepted")
	// ErrOrigin reports a request that its token does not vouch for.
	ErrOrigin = errors.New("the request is not one that Teams vouches for")
)

// Verifier checks who sent a request.
type Verifier struct {
	keys *keys
	now  func() time.Time
}

// NewVerifier checks with the keys that h leads to. Its clock defaults to the
// process clock.
func NewVerifier(h Hosts, now func() time.Time) *Verifier {
	if now == nil {
		now = time.Now
	}
	return &Verifier{now: now, keys: &keys{metadata: h.Metadata, http: caller(), now: now}}
}

type claims struct {
	jwt.RegisteredClaims

	ServiceURL string `json:"serviceurl"`
}

// Signed is what an accepted token vouches for.
type Signed struct {
	address  string
	services []string
	plain    bool
}

// Verify accepts the Authorization header of a request to the bot appID when it
// holds a token of Microsoft's for that bot. It is ErrToken otherwise, and any
// other error means that the token could not be judged.
func (v *Verifier) Verify(ctx context.Context, header, appID string) (Signed, error) {
	raw, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || raw == "" || appID == "" {
		return Signed{}, ErrToken
	}
	var c claims
	var by signer
	var unread error
	_, err := jwt.ParseWithClaims(raw, &c, func(t *jwt.Token) (any, error) {
		id, _ := t.Header["kid"].(string)
		var found bool
		by, found, unread = v.keys.find(ctx, id)
		if unread != nil || !found {
			return nil, ErrToken
		}
		return by.key, nil
	},
		// The algorithm is fixed here: a token that chose its own could be
		// signed with what everybody can read.
		jwt.WithValidMethods([]string{jwt.SigningMethodRS256.Alg()}), jwt.WithIssuer(issuer), jwt.WithAudience(appID),
		jwt.WithExpirationRequired(), jwt.WithLeeway(skew), jwt.WithTimeFunc(v.now))
	if unread != nil {
		return Signed{}, unread
	}
	if err != nil {
		return Signed{}, ErrToken //nolint:nilerr // the parser's words are for whoever sent the token
	}
	return Signed{address: c.ServiceURL, services: by.endorsements, plain: strings.HasPrefix(v.keys.metadata, "http://")}, nil
}

// Vouches accepts a request that says it came from the service channel and is
// to be answered at address, and answers that address as the token names it.
func (s Signed) Vouches(channel, address string) (string, error) {
	if channel != service || !slices.Contains(s.services, channel) {
		return "", fmt.Errorf("%w: it came through %q", ErrOrigin, channel)
	}
	if s.address == "" || !strings.EqualFold(bare(s.address), bare(address)) {
		return "", fmt.Errorf("%w: its address is not the token's", ErrOrigin)
	}
	// The bot's token goes there. Only an installation whose settings already
	// have the keys read without encryption, as a test does, sends it so.
	if !s.plain && !strings.HasPrefix(strings.ToLower(s.address), "https://") {
		return "", fmt.Errorf("%w: its address is not encrypted", ErrOrigin)
	}
	return bare(s.address), nil
}

func bare(address string) string { return strings.TrimRight(address, "/") }

// caller calls Microsoft. It follows no redirect, which would send a secret or
// a token to an address nothing vouches for.
func caller() *http.Client {
	return &http.Client{
		Transport:     client.Transport{Dependency: client.Teams},
		Timeout:       timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
