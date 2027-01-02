package webhooks

import (
	"context"
	"crypto/fips140"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"golang.org/x/net/http/httpguts"
	"golang.org/x/text/unicode/norm"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/kernel/search"
	"github.com/weaveplatform/infraweave/internal/platform/crypt"
)

// Webhook is an endpoint requests are sent to. Slug and Name identify a
// named webhook to people, and Headers are the names of its secret headers,
// sorted. A stack's or module's webhook has an Owner and none of these, nor
// a space. Nor has the account's audit webhook, and Runs is whether that one
// is sent run state changes.
type Webhook struct {
	ID                   kernel.ULID
	Account              kernel.AccountID
	Space                kernel.ULID
	Owner                Owner
	Slug, Name           string
	Endpoint             string
	Enabled, Retry       bool
	Audit, Runs          bool
	Labels               []string
	Headers              []string
	CreatedAt, UpdatedAt time.Time
	Version              int64
}

// Input is what a caller sets on a named webhook. A Secret that is nil or
// empty keeps the one stored: the API answers an empty one, so an answer
// that is sent back must not remove it.
type Input struct {
	Name     string   `json:"name"`
	Space    string   `json:"space"`
	Endpoint string   `json:"endpoint"`
	Enabled  bool     `json:"enabled"`
	Retry    bool     `json:"retryOnFailure"`
	Labels   []string `json:"labels"`
	Secret   *string  `json:"-"`
}

// Header is one secret header.
type Header struct {
	Name  string
	Value crypt.Value
}

// Labelled is what a notification policy reads of a named webhook.
type Labelled struct {
	Slug   string
	Labels []string
}

// Fields are the fields a search of named webhooks filters and orders by.
var Fields = []search.Field{
	{Name: "name", Type: search.String, Orderable: true},
	{Name: "label", Type: search.String},
	{Name: "space", Type: search.String},
	{Name: "enabled", Type: search.Boolean},
	{Name: "createdAt", Type: search.Time, Orderable: true},
	{Name: "updatedAt", Type: search.Time, Orderable: true},
}

// Scope is the spaces a search reads and the account's tree that names them.
type Scope struct {
	Reachable []kernel.ULID
	Tree      []accessapi.SpaceNode
}

// Lock says whether a read holds its row for the caller's transaction.
type Lock bool

// The locks.
const (
	NoLock Lock = false
	Update Lock = true
)

// Store keeps webhooks. Its writes join the caller's transaction. A nil
// secret leaves the stored one.
type Store interface {
	CreateWebhook(ctx context.Context, w Webhook, secret *crypt.Value) error
	WriteWebhook(ctx context.Context, w Webhook, secret *crypt.Value) error
	DeleteWebhook(ctx context.Context, account kernel.AccountID, id kernel.ULID) error
	NamedWebhook(ctx context.Context, account kernel.AccountID, slug string, lock Lock) (Webhook, error)
	// OwnedWebhook reads the webhook id of the stack or module owner.
	OwnedWebhook(ctx context.Context, account kernel.AccountID, owner, id kernel.ULID, lock Lock) (Webhook, error)
	// OwnedWebhooks reads those of every one of owners, by age.
	OwnedWebhooks(ctx context.Context, account kernel.AccountID, owners []kernel.ULID) ([]Webhook, error)
	DeleteOwned(ctx context.Context, account kernel.AccountID, owner kernel.ULID) error
	SetWebhookHeaders(ctx context.Context, w Webhook, headers []Header) error
	// DeleteWebhookHeaders answers the names it removed.
	DeleteWebhookHeaders(ctx context.Context, w Webhook, names []string) ([]string, error)
	SearchWebhooks(ctx context.Context, account kernel.AccountID, in search.Input, scope Scope) (search.Result[Webhook], error)
	SuggestWebhooks(ctx context.Context, account kernel.AccountID, in search.SuggestionsInput, scope Scope) (search.Suggestions, error)
	CountNamedWebhooks(ctx context.Context, account kernel.AccountID) (int64, error)
	WebhookInSpace(ctx context.Context, account kernel.AccountID, space kernel.ULID) (bool, error)
	// WebhooksIn are the named webhooks in spaces, by ID.
	WebhooksIn(ctx context.Context, account kernel.AccountID, spaces []kernel.ULID) ([]Labelled, error)
	Audit(ctx context.Context, e kernel.AuditEntry) error
}

// ErrNotFound is a webhook the account does not have or the caller may not
// read.
var ErrNotFound = errors.New("no such webhook")

// Taken is a name, an ID or an endpoint another webhook holds.
type Taken struct{ Detail string }

func (t *Taken) Error() string { return t.Detail }

// The refusals of a named webhook whose name or ID another holds.
const (
	NameTaken = "webhook integration with this name already exists for this account"
	IDTaken   = "webhook integration with an ID made from this name already exists for this account"
)

// NoSpace is a space the account does not have or the caller may not read.
type NoSpace struct{ Slug string }

func (n *NoSpace) Error() string { return fmt.Sprintf("no space %q", n.Slug) }

// Denied is an action the caller may not perform, beyond the one the route
// decided.
type Denied struct{ Action accessapi.Action }

func (d *Denied) Error() string { return fmt.Sprintf("you may not perform %s here", d.Action) }

const refused = "The webhook is refused."

func field(pointer, reason, message string) kernel.FieldError {
	return kernel.FieldError{Pointer: pointer, Reason: reason, Message: message}
}

func check(in Input) error {
	var errs []kernel.FieldError
	switch {
	case strings.TrimSpace(in.Name) == "":
		errs = append(errs, field("/name", kernel.ReasonRequired, "name must not be empty"))
	case slug(in.Name) == "":
		errs = append(errs, field("/name", kernel.ReasonFormat, "name must hold a letter from a to z or a digit"))
	}
	return refuse(append(errs, checkSending(in.Endpoint, in.Secret)...))
}

// checkSending refuses an endpoint and a secret no request can be sent
// with.
func checkSending(endpoint string, secret *string) []kernel.FieldError {
	var errs []kernel.FieldError
	if e := CheckEndpoint(endpoint); e != nil {
		errs = append(errs, *e)
	}
	if secret != nil && *secret != "" && ShortSecret([]byte(*secret)) {
		errs = append(errs, field("/secret", kernel.ReasonFormat, fmt.Sprintf("secret must hold at least %d bytes in FIPS 140-3 mode", MinFIPSSecret)))
	}
	return errs
}

func refuse(errs []kernel.FieldError) error {
	if len(errs) == 0 {
		return nil
	}
	return &kernel.Invalid{Detail: refused, Errors: errs}
}

// CheckEndpoint refuses an endpoint no request can be sent to.
func CheckEndpoint(endpoint string) *kernel.FieldError {
	refuse := func(reason, message string) *kernel.FieldError {
		e := field("/endpoint", reason, message)
		return &e
	}
	if strings.TrimSpace(endpoint) == "" {
		return refuse(kernel.ReasonRequired, "endpoint must not be empty")
	}
	u, err := url.ParseRequestURI(endpoint)
	switch {
	case err != nil:
		return refuse(kernel.ReasonFormat, fmt.Sprintf("endpoint must be a valid URL (%s)", err))
	case u.Scheme != "http" && u.Scheme != "https":
		return refuse(kernel.ReasonFormat, fmt.Sprintf("endpoint must be a valid URL (the scheme %q is not http or https)", u.Scheme))
	case u.User != nil:
		// An endpoint is answered and audited as it is.
		return refuse(kernel.ReasonFormat, "endpoint must not hold a user name or a password; set a secret header named Authorization instead")
	case u.Hostname() == "":
		return refuse(kernel.ReasonFormat, "endpoint must be a valid URL (the host is missing)")
	}
	return nil
}

func checkHeaders(headers []Header) error { return refuse(CheckHeaders("", headers)) }

// CheckHeaders refuses headers no request could carry: sending them would
// fail every delivery. They are the entries of the map at the pointer under.
func CheckHeaders(under string, headers []Header) []kernel.FieldError {
	var errs []kernel.FieldError
	for i, h := range headers {
		at := fmt.Sprintf("%s/entries/%d", under, i)
		switch {
		case strings.ContainsFunc(h.Name, unicode.IsSpace):
			errs = append(errs, field(at+"/key", kernel.ReasonFormat, fmt.Sprintf("invalid key %q: whitespace is not allowed", h.Name)))
		case !httpguts.ValidHeaderFieldName(h.Name):
			errs = append(errs, field(at+"/key", kernel.ReasonFormat, fmt.Sprintf("invalid key %q: it is not the name of an HTTP header", h.Name)))
		}
		if !httpguts.ValidHeaderFieldValue(string(h.Value.Reveal())) {
			errs = append(errs, field(at+"/value", kernel.ReasonFormat, "the value holds a character an HTTP header can't carry"))
		}
	}
	return errs
}

// slug is the ID of a webhook named name. A letter with a diacritic counts
// as the letter.
func slug(name string) string {
	plain := strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Mn, r) {
			return -1
		}
		return r
	}, norm.NFKD.String(name))
	return kernel.SlugFrom(plain).String()
}

// Labels are labels, each once, sorted.
func Labels(labels []string) []string {
	out := append([]string{}, labels...)
	slices.Sort(out)
	return slices.Compact(out)
}

// Reach is the spaces a policy in space takes webhooks from: space, then
// each ancestor reached through an unbroken chain of spaces that inherit.
//
// ref: decision 0007 § "Evaluation"
func Reach(tree []accessapi.SpaceNode, space kernel.ULID) []kernel.ULID {
	nodes := make(map[kernel.ULID]accessapi.SpaceNode, len(tree))
	for _, n := range tree {
		nodes[n.ID] = n
	}
	out := []kernel.ULID{space}
	for at := nodes[space]; at.Inherit && !at.Parent.IsZero(); at = nodes[at.Parent] {
		out = append(out, at.Parent)
	}
	return out
}

// MinFIPSSecret is the shortest key HMAC takes in FIPS 140-only mode, in
// bytes. The library panics on a shorter one.
const MinFIPSSecret = 14

// ShortSecret reports whether this process can't sign with secret.
func ShortSecret(secret []byte) bool { return fips140.Enforced() && len(secret) < MinFIPSSecret }
