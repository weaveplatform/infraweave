package githubfake

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// The faults the fake answers one request with besides Fail's.
const (
	// Malformed answers 200 with a body that is not JSON.
	Malformed Fault = iota + Hang + 1
	// SlowBody answers 200 with its headers and then no body until the
	// request's context ends.
	SlowBody
)

// oauthState is what the OAuth routes hold: OAuth Apps, users, their
// organization memberships and teams, the codes and tokens issued, each
// token with the App that issued it.
type oauthState struct {
	clients map[string]string
	users   map[string]*oauthUser
	members map[string]map[string]string
	teams   map[string]map[string][]string
	next    string
	codes   map[string]oauthCode
	tokens  map[string]oauthToken
	once    []onceFault
}

// oauthToken is a token acting as login, which the OAuth App client
// issued; an empty client is no App's, as a personal access token is.
type oauthToken struct {
	login, client string
}

// oauthUser is a user the OAuth routes sign in.
type oauthUser struct {
	id                 int64
	login, name, email string
	verified           bool
}

// oauthCode is a code the authorize route issued, until the token route
// redeems it once.
type oauthCode struct {
	client, login, redirect, challenge string
}

// onceFault answers the next request whose path starts with prefix.
type onceFault struct {
	prefix string
	fault  Fault
}

func (f *Fake) oauth() *oauthState {
	if f.oauthState == nil {
		f.oauthState = &oauthState{
			clients: map[string]string{}, users: map[string]*oauthUser{},
			members: map[string]map[string]string{}, teams: map[string]map[string][]string{},
			codes: map[string]oauthCode{}, tokens: map[string]oauthToken{},
		}
	}
	return f.oauthState
}

// AddOAuthApp registers an OAuth App's client ID with its secret.
func (f *Fake) AddOAuthApp(clientID, secret string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.oauth().clients[clientID] = secret
}

// AddUser registers a user under login, with name and a primary e-mail,
// verified or not, and returns its numeric ID.
func (f *Fake) AddUser(login, name, email string, verified bool) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	f.oauth().users[login] = &oauthUser{id: f.nextID, login: login, name: name, email: email, verified: verified}
	return f.nextID
}

// SetMembership makes login's membership of the organization org the role
// admin or member, in the state active or pending; an empty role removes
// it.
func (f *Fake) SetMembership(org, login, role, state string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o := f.oauth()
	if o.members[org] == nil {
		o.members[org] = map[string]string{}
	}
	if role == "" {
		delete(o.members[org], login)
		return
	}
	o.members[org][login] = role + "/" + state
}

// AddTeam adds the team slug of org with members.
func (f *Fake) AddTeam(org, slug string, members ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o := f.oauth()
	if o.teams[org] == nil {
		o.teams[org] = map[string][]string{}
	}
	o.teams[org][slug] = append(o.teams[org][slug], members...)
}

// SignInNext makes login the user the authorize route signs in, as if the
// browser had signed in to GitHub as it.
func (f *Fake) SignInNext(login string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.oauth().next = login
}

// UserToken mints a token acting as login, as a token a person holds
// already, which the OAuth App clientID issued; an empty clientID mints
// one no App issued, as a personal access token is. The App need not be
// one AddOAuthApp registered, so a test mints another App's token.
func (f *Fake) UserToken(login, clientID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	tok := "gho_" + secret()
	if clientID == "" {
		tok = "ghp_" + secret()
	}
	f.oauth().tokens[tok] = oauthToken{login: login, client: clientID}
	return tok
}

// FailNext answers the next request whose path, under /api/v3 on GitHub
// Enterprise Server's layout, starts with prefix with fault, and only it.
func (f *Fake) FailNext(prefix string, fault Fault) {
	f.mu.Lock()
	defer f.mu.Unlock()
	o := f.oauth()
	o.once = append(o.once, onceFault{prefix: prefix, fault: fault})
}

// takeOnce removes and answers the first one-request fault whose prefix
// starts path.
func (f *Fake) takeOnce(path string) (Fault, bool) {
	if f.oauthState == nil {
		return None, false
	}
	o := f.oauthState
	for i, of := range o.once {
		if strings.HasPrefix(path, of.prefix) {
			o.once = slices.Delete(o.once, i, i+1)
			return of.fault, true
		}
	}
	return None, false
}

// oauthRoutes mounts GitHub's OAuth web flow, which both layouts serve at
// the host root.
func (f *Fake) oauthRoutes(r chi.Router) {
	r.Get("/login/oauth/authorize", f.authorize)
	r.Post("/login/oauth/access_token", f.redeem)
}

// userRoutes mounts the reads of the user an OAuth token acts for, and
// an OAuth App's check of a token, under /api/v3 on GitHub Enterprise
// Server and at api.github.com's root.
func (f *Fake) userRoutes(r chi.Router) {
	r.Post("/applications/{client_id}/token", f.checkToken)
	r.Group(func(r chi.Router) {
		r.Use(f.asUser)
		r.Get("/user", f.user)
		r.Get("/user/emails", f.emails)
		r.Get("/user/teams", f.userTeams)
		r.Get("/user/orgs", f.userOrgs)
		r.Get("/orgs/{org}/memberships/{username}", f.membership)
	})
}

// authorize signs in the user SignInNext named and sends the browser back
// to the redirect URI with a code and the state, as GitHub does once its
// user authorizes the App. It needs a known client and a PKCE S256
// challenge.
func (f *Fake) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	redirect, err := url.Parse(q.Get("redirect_uri"))
	f.mu.Lock()
	o := f.oauth()
	_, known := o.clients[q.Get("client_id")]
	login := o.next
	f.mu.Unlock()
	if !known || err != nil || redirect.Scheme == "" || login == "" ||
		q.Get("code_challenge") == "" || q.Get("code_challenge_method") != "S256" {
		http.Error(w, "The authorization request is not one GitHub completes.", http.StatusBadRequest)
		return
	}
	code := secret()
	f.mu.Lock()
	o.codes[code] = oauthCode{
		client: q.Get("client_id"), login: login, redirect: q.Get("redirect_uri"), challenge: q.Get("code_challenge"),
	}
	f.mu.Unlock()
	back := redirect.Query()
	back.Set("code", code)
	back.Set("state", q.Get("state"))
	redirect.RawQuery = back.Encode()
	w.Header().Set("Location", redirect.String())
	w.WriteHeader(http.StatusFound)
}

// redeem exchanges a code once for a token acting as its user, given the
// client's secret, the code's redirect URI when the request names one,
// and the verifier of its challenge. A refusal is GitHub's: 200 with an
// error, as JSON when the request accepts it.
func (f *Fake) redeem(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		oauthAnswer(w, r, url.Values{"error": {"invalid_request"}})
		return
	}
	in := r.PostForm
	f.mu.Lock()
	defer f.mu.Unlock()
	o := f.oauth()
	want, known := o.clients[in.Get("client_id")]
	if !known || subtle.ConstantTimeCompare([]byte(want), []byte(in.Get("client_secret"))) != 1 {
		oauthAnswer(w, r, url.Values{"error": {"incorrect_client_credentials"}})
		return
	}
	c, ok := o.codes[in.Get("code")]
	delete(o.codes, in.Get("code"))
	sum := sha256.Sum256([]byte(in.Get("code_verifier")))
	if !ok || c.client != in.Get("client_id") ||
		in.Get("redirect_uri") != "" && in.Get("redirect_uri") != c.redirect ||
		base64.RawURLEncoding.EncodeToString(sum[:]) != c.challenge {
		oauthAnswer(w, r, url.Values{"error": {"bad_verification_code"}})
		return
	}
	tok := "gho_" + secret()
	o.tokens[tok] = oauthToken{login: c.login, client: c.client}
	oauthAnswer(w, r, url.Values{
		"access_token": {tok}, "token_type": {"bearer"}, "scope": {"read:org,user:email"},
	})
}

// oauthAnswer answers v as JSON when the request accepts it, and as a
// form otherwise, as GitHub's token endpoint does.
func oauthAnswer(w http.ResponseWriter, r *http.Request, v url.Values) {
	if strings.Contains(r.Header.Get("Accept"), "json") {
		out := map[string]string{}
		for k := range v {
			out[k] = v.Get(k)
		}
		answer(w, http.StatusOK, out)
		return
	}
	w.Header().Set("Content-Type", "application/x-www-form-urlencoded")
	_, _ = w.Write([]byte(v.Encode()))
}

// maxCheck bounds the body of a check of a token, an object naming one
// token.
const maxCheck = 1 << 16

// checkToken answers the check of a token by the OAuth App the path
// names, authenticated with the App's client ID and secret as basic
// credentials, as GitHub does: the token and the user it acts for when
// the App issued it, 404 when another App or none did or the token is
// unknown, 422 to a body naming no token, and 401 to other credentials.
func (f *Fake) checkToken(w http.ResponseWriter, r *http.Request) {
	client := chi.URLParam(r, "client_id")
	id, pass, basic := r.BasicAuth()
	var in struct {
		AccessToken string `json:"access_token"` //nolint:tagliatelle // GitHub's spelling
	}
	named := json.NewDecoder(io.LimitReader(r.Body, maxCheck)).Decode(&in) == nil && in.AccessToken != ""
	f.mu.Lock()
	o := f.oauth()
	want, known := o.clients[client]
	tok, issued := o.tokens[in.AccessToken]
	u, ok := o.users[tok.login]
	f.mu.Unlock()
	switch {
	case !basic || !known || id != client || subtle.ConstantTimeCompare([]byte(want), []byte(pass)) != 1:
		answer(w, http.StatusUnauthorized, message("Bad credentials"))
	case !named:
		answer(w, http.StatusUnprocessableEntity, message("Validation Failed"))
	case !issued || !ok || tok.client != client:
		answer(w, http.StatusNotFound, message("Not Found"))
	default:
		answer(w, http.StatusOK, map[string]any{
			"token": in.AccessToken, "scopes": []string{"read:org", "user:email"},
			"app":  map[string]string{"client_id": client, "name": client},
			"user": map[string]any{"id": u.id, "login": u.login, "type": "User"},
		})
	}
}

type userKey struct{}

// asUser admits a request bearing an OAuth token of a known user.
func (f *Fake) asUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		tok, ok := strings.CutPrefix(auth, "token ")
		if !ok {
			tok, _ = strings.CutPrefix(auth, "Bearer ")
		}
		f.mu.Lock()
		o := f.oauth()
		u, ok := o.users[o.tokens[tok].login]
		f.mu.Unlock()
		if !ok || tok == "" {
			answer(w, http.StatusUnauthorized, message("Bad credentials"))
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), userKey{}, u)))
	})
}

func current(r *http.Request) *oauthUser {
	return r.Context().Value(userKey{}).(*oauthUser) //nolint:forcetypeassert // asUser sets it
}

func (f *Fake) user(w http.ResponseWriter, r *http.Request) {
	u := current(r)
	answer(w, http.StatusOK, map[string]any{
		"id": u.id, "login": u.login, "name": u.name, "type": "User",
		"avatar_url": "https://avatars.example.com/" + u.login,
	})
}

func (f *Fake) emails(w http.ResponseWriter, r *http.Request) {
	u := current(r)
	out := []map[string]any{{"email": u.login + "@users.noreply.example.com", "primary": false, "verified": true}}
	if u.email != "" {
		out = append(out, map[string]any{"email": u.email, "primary": true, "verified": u.verified})
	}
	paged(w, r, out, func(page []map[string]any) any { return page })
}

func (f *Fake) userTeams(w http.ResponseWriter, r *http.Request) {
	u := current(r)
	f.mu.Lock()
	var out []map[string]any
	o := f.oauth()
	for _, org := range slices.Sorted(maps.Keys(o.teams)) {
		for _, slug := range slices.Sorted(maps.Keys(o.teams[org])) {
			if slices.Contains(o.teams[org][slug], u.login) {
				out = append(out, map[string]any{
					"slug": slug, "name": slug, "organization": map[string]string{"login": org},
				})
			}
		}
	}
	f.mu.Unlock()
	paged(w, r, out, func(page []map[string]any) any { return page })
}

func (f *Fake) userOrgs(w http.ResponseWriter, r *http.Request) {
	u := current(r)
	f.mu.Lock()
	var out []map[string]any
	o := f.oauth()
	for _, org := range slices.Sorted(maps.Keys(o.members)) {
		if _, ok := o.members[org][u.login]; ok {
			out = append(out, map[string]any{"login": org})
		}
	}
	f.mu.Unlock()
	paged(w, r, out, func(page []map[string]any) any { return page })
}

// membership answers the user's membership of the organization, and 404
// when it holds none, as GitHub answers a member's read.
func (f *Fake) membership(w http.ResponseWriter, r *http.Request) {
	org, login := chi.URLParam(r, "org"), chi.URLParam(r, "username")
	f.mu.Lock()
	m, ok := f.oauth().members[org][login]
	f.mu.Unlock()
	if !ok {
		answer(w, http.StatusNotFound, message("Not Found"))
		return
	}
	role, state, _ := strings.Cut(m, "/")
	answer(w, http.StatusOK, map[string]any{
		"state": state, "role": role,
		"organization": map[string]string{"login": org}, "user": map[string]string{"login": login},
	})
}

// once answers fault for a request FailNext chose, and reports whether it
// did.
func once(w http.ResponseWriter, r *http.Request, fault Fault) bool {
	switch fault {
	case Malformed:
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("<html>not JSON</html>"))
	case SlowBody:
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if fl, ok := w.(http.Flusher); ok {
			fl.Flush()
		}
		select {
		case <-r.Context().Done():
		case <-time.After(time.Minute):
		}
	default:
		return false
	}
	return true
}
