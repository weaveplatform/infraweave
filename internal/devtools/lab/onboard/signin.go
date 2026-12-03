package onboard

import (
	"bytes"
	"context"
	"net/http"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

// maxHops bounds the identity provider's pages: a redirect to its
// connector, the form, and a redirect back through its approval take
// fewer.
const maxHops = 10

// signIn plays the browser from the platform's sign-in start to its
// callback. The start redirects to the identity provider, whose pages are
// followed and whose password form is filled until a redirect leaves its
// host, which must be the platform's callback; the callback sets the
// session cookie.
func (b *browser) signIn(ctx context.Context, start, login, password string) error {
	a, err := b.get(ctx, "sign-in start", start, http.StatusFound, http.StatusSeeOther)
	if err != nil {
		return err
	}
	next, err := follow(start, a)
	platform, perr := url.Parse(b.origin)
	if err != nil || perr != nil || next.Host == platform.Host {
		return refused("sign-in start")
	}
	issuer := next.Host
	for range maxHops {
		a, err = b.get(ctx, "identity provider sign-in", next.String(), http.StatusOK, http.StatusFound, http.StatusSeeOther)
		if err != nil {
			return err
		}
		at := next
		if a.status == http.StatusOK {
			action, fields, ok := passwordForm(a.body)
			if !ok {
				return refused("identity provider sign-in form")
			}
			fields.Set("login", login)
			fields.Set("password", password)
			target, err := at.Parse(action)
			if err != nil {
				return refused("identity provider sign-in form")
			}
			a, err = b.postForm(ctx, "identity provider password", target.String(), fields, http.StatusFound, http.StatusSeeOther)
			if err != nil {
				return err
			}
		}
		if next, err = follow(at.String(), a); err != nil {
			return refused("identity provider redirects")
		}
		if next.Host != issuer {
			return b.callback(ctx, next)
		}
	}
	return refused("identity provider redirects")
}

// callback finishes a sign-in at the platform's callback, and nowhere
// else.
func (b *browser) callback(ctx context.Context, at *url.URL) error {
	if !strings.HasPrefix(at.String(), b.origin+"/auth/oidc/callback?") {
		return refused("identity provider return")
	}
	a, err := b.get(ctx, "sign-in callback", at.String(), http.StatusFound, http.StatusSeeOther)
	if err != nil {
		return err
	}
	// The jar may still hold the break-glass session, so the callback's
	// own answer must set the signed-in one.
	for _, c := range (&http.Response{Header: a.header}).Cookies() {
		if strings.HasSuffix(c.Name, sessionCookie) && c.Value != "" {
			return nil
		}
	}
	return refused("sign-in session")
}

// follow resolves a redirect's Location against the URL it answered.
func follow(from string, a answer) (*url.URL, error) {
	base, err := url.Parse(from)
	if err != nil {
		return nil, err //nolint:wrapcheck // the caller refuses the step
	}
	return base.Parse(a.header.Get("Location")) //nolint:wrapcheck // the caller refuses the step
}

// passwordForm returns the action and named inputs of a page's first
// form, which must ask for a login and a password.
func passwordForm(page []byte) (string, url.Values, bool) {
	z := html.NewTokenizer(bytes.NewReader(page))
	var (
		action string
		fields url.Values
	)
	for {
		switch z.Next() {
		case html.ErrorToken:
			ok := fields != nil && fields.Has("login") && fields.Has("password")
			return action, fields, ok
		case html.StartTagToken, html.SelfClosingTagToken:
			t := z.Token()
			switch {
			case t.Data == "form" && fields == nil:
				fields = url.Values{}
				action = attr(t, "action")
			case t.Data == "form":
				ok := fields.Has("login") && fields.Has("password")
				return action, fields, ok
			case t.Data == "input" && fields != nil && attr(t, "name") != "":
				fields.Set(attr(t, "name"), attr(t, "value"))
			}
		default:
		}
	}
}

func attr(t html.Token, name string) string {
	for _, a := range t.Attr {
		if a.Key == name {
			return a.Val
		}
	}
	return ""
}
