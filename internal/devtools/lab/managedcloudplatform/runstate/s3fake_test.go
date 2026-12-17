package runstate_test

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
)

const (
	bucket  = "iw-planted-run-state-fixture"
	region  = "eu-north-1"
	role    = "arn:aws:iam::123456789012:role/infraweave-planted-run-state"
	webRole = "arn:aws:iam::123456789012:role/infraweave-lab-ci"
	owner   = "iw-lab-0123456789abcdef0123456789abcdef"
	other   = "iw-lab-fedcba9876543210fedcba9876543210"
)

// The access keys the fake's STS issues, and the static key a test's
// environment carries: each S3 request records the one it was signed
// with.
const (
	staticKey  = "AKIASTATICFIXTURE"
	roleKey    = "ASIAROLEFIXTURE"
	webKey     = "ASIAWEBFIXTURE"
	webToken   = "web-identity-token"
	xmlHeading = `<?xml version="1.0" encoding="UTF-8"?>`
)

// s3Fake is the five S3 calls the store makes, PutObject, GetObject,
// ListObjectsV2, DeleteObject and DeleteObjects, path-style in one
// bucket, and STS's AssumeRole and AssumeRoleWithWebIdentity, on chi.
type s3Fake struct {
	mu      sync.Mutex
	objects map[string][]byte
	// keys is every object key a request named, in order; signers the
	// access key each S3 request was signed with; assumed the roles STS
	// was asked for.
	keys, signers, assumed []string
	// encrypted is the server-side encryption every PutObject asked for.
	encrypted []string
	// pageSize bounds each listing page; undeletable keys are reported
	// as errors by DeleteObjects.
	pageSize    int
	undeletable map[string]bool
}

var credential = regexp.MustCompile(`Credential=([A-Z0-9]+)/`)

func newS3Fake(t *testing.T) (*s3Fake, string) {
	t.Helper()
	f := &s3Fake{objects: map[string][]byte{}, pageSize: 1000, undeletable: map[string]bool{}}
	r := chi.NewRouter()
	r.Post("/", f.sts)
	r.Route("/"+bucket, func(r chi.Router) {
		r.Use(f.signed)
		r.Get("/", f.list)
		r.Post("/", f.deleteObjects)
		r.Put("/*", f.put)
		r.Get("/*", f.get)
		r.Delete("/*", f.deleteObject)
	})
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return f, srv.URL
}

// environ is the environment of a caller with the static key, an empty
// shared configuration and the fake as S3's and STS's endpoint.
func environ(t *testing.T, url string, extra ...string) []string {
	t.Helper()
	dir := t.TempDir()
	cfg, creds := filepath.Join(dir, "config"), filepath.Join(dir, "credentials")
	for _, file := range []string{cfg, creds} {
		if err := os.WriteFile(file, []byte("[default]\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return append([]string{
		"AWS_PROFILE=default", "AWS_CONFIG_FILE=" + cfg, "AWS_SHARED_CREDENTIALS_FILE=" + creds,
		"AWS_ACCESS_KEY_ID=" + staticKey, "AWS_SECRET_ACCESS_KEY=static-secret",
		"AWS_ENDPOINT_URL_S3=" + url, "AWS_ENDPOINT_URL_STS=" + url,
	}, extra...)
}

func (f *s3Fake) signed(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		signer := ""
		if m := credential.FindStringSubmatch(r.Header.Get("Authorization")); m != nil {
			signer = m[1]
		}
		f.mu.Lock()
		f.signers = append(f.signers, signer)
		f.mu.Unlock()
		next.ServeHTTP(w, r)
	})
}

func (f *s3Fake) key(r *http.Request) string {
	key := chi.URLParam(r, "*")
	f.mu.Lock()
	f.keys = append(f.keys, key)
	f.mu.Unlock()
	return key
}

func (f *s3Fake) put(w http.ResponseWriter, r *http.Request) {
	key := f.key(r)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[key] = body
	f.encrypted = append(f.encrypted, r.Header.Get("X-Amz-Server-Side-Encryption"))
	w.WriteHeader(http.StatusOK)
}

func (f *s3Fake) get(w http.ResponseWriter, r *http.Request) {
	key := f.key(r)
	f.mu.Lock()
	body, ok := f.objects[key]
	f.mu.Unlock()
	if !ok {
		w.Header().Set("Content-Type", "application/xml")
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprintf(w, xmlHeading+`<Error><Code>NoSuchKey</Code><Message>The specified key does not exist.</Message><Key>%s</Key></Error>`, key)
		return
	}
	w.Header().Set("Content-Length", fmt.Sprint(len(body)))
	_, _ = w.Write(body)
}

func (f *s3Fake) deleteObject(w http.ResponseWriter, r *http.Request) {
	key := f.key(r)
	f.mu.Lock()
	delete(f.objects, key)
	f.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

// list answers ListObjectsV2: the keys under prefix after the
// continuation token, those with the delimiter after the prefix rolled up
// into common prefixes, at most pageSize entries a page.
func (f *s3Fake) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if q.Get("list-type") != "2" {
		http.Error(w, "only ListObjectsV2", http.StatusBadRequest)
		return
	}
	prefix, delimiter, after := q.Get("prefix"), q.Get("delimiter"), q.Get("continuation-token")
	f.mu.Lock()
	f.keys = append(f.keys, prefix)
	var entries []string
	for key := range f.objects {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		entry := key
		if delimiter != "" {
			if i := strings.Index(key[len(prefix):], delimiter); i >= 0 {
				entry = key[:len(prefix)+i+len(delimiter)]
			}
		}
		if !slices.Contains(entries, entry) {
			entries = append(entries, entry)
		}
	}
	pageSize := f.pageSize
	f.mu.Unlock()
	slices.Sort(entries)
	start := 0
	if after != "" {
		start = slices.IndexFunc(entries, func(e string) bool { return e > after })
		if start < 0 {
			start = len(entries)
		}
	}
	page := entries[start:min(len(entries), start+pageSize)]
	var b strings.Builder
	fmt.Fprintf(&b, xmlHeading+`<ListBucketResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Name>%s</Name><Prefix>%s</Prefix><KeyCount>%d</KeyCount><MaxKeys>%d</MaxKeys>`,
		bucket, prefix, len(page), pageSize)
	truncated := start+len(page) < len(entries)
	fmt.Fprintf(&b, "<IsTruncated>%t</IsTruncated>", truncated)
	if truncated {
		fmt.Fprintf(&b, "<NextContinuationToken>%s</NextContinuationToken>", page[len(page)-1])
	}
	for _, e := range page {
		if delimiter != "" && strings.HasSuffix(e, delimiter) {
			fmt.Fprintf(&b, "<CommonPrefixes><Prefix>%s</Prefix></CommonPrefixes>", e)
			continue
		}
		fmt.Fprintf(&b, "<Contents><Key>%s</Key><Size>1</Size></Contents>", e)
	}
	b.WriteString("</ListBucketResult>")
	w.Header().Set("Content-Type", "application/xml")
	_, _ = io.WriteString(w, b.String())
}

// deleteObjects answers DeleteObjects in quiet mode: only the keys it did
// not delete are named.
func (f *s3Fake) deleteObjects(w http.ResponseWriter, r *http.Request) {
	if _, ok := r.URL.Query()["delete"]; !ok {
		http.Error(w, "only DeleteObjects", http.StatusBadRequest)
		return
	}
	var req struct {
		Objects []struct {
			Key string `xml:"Key"`
		} `xml:"Object"`
	}
	if err := xml.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var b strings.Builder
	b.WriteString(xmlHeading + `<DeleteResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/">`)
	f.mu.Lock()
	for _, o := range req.Objects {
		f.keys = append(f.keys, o.Key)
		if f.undeletable[o.Key] {
			fmt.Fprintf(&b, "<Error><Key>%s</Key><Code>AccessDenied</Code><Message>Access Denied</Message></Error>", o.Key)
			continue
		}
		delete(f.objects, o.Key)
	}
	f.mu.Unlock()
	b.WriteString("</DeleteResult>")
	w.Header().Set("Content-Type", "application/xml")
	_, _ = io.WriteString(w, b.String())
}

// sts answers AssumeRole with roleKey and AssumeRoleWithWebIdentity, for
// webToken alone, with webKey.
func (f *s3Fake) sts(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	action, key := r.Form.Get("Action"), ""
	switch action {
	case "AssumeRole":
		key = roleKey
	case "AssumeRoleWithWebIdentity":
		if r.Form.Get("WebIdentityToken") != webToken {
			http.Error(w, "invalid token", http.StatusForbidden)
			return
		}
		key = webKey
	default:
		http.Error(w, "unknown action", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.assumed = append(f.assumed, action+" "+r.Form.Get("RoleArn"))
	f.mu.Unlock()
	w.Header().Set("Content-Type", "text/xml")
	_, _ = fmt.Fprintf(w, `<%[1]sResponse xmlns="https://sts.amazonaws.com/doc/2011-06-15/"><%[1]sResult>`+
		`<Credentials><AccessKeyId>%[2]s</AccessKeyId><SecretAccessKey>fixture-secret</SecretAccessKey>`+
		`<SessionToken>fixture-session</SessionToken><Expiration>2099-01-01T00:00:00Z</Expiration></Credentials>`+
		`<AssumedRoleUser><Arn>%[3]s</Arn><AssumedRoleId>AROAFIXTURE:session</AssumedRoleId></AssumedRoleUser>`+
		`</%[1]sResult><ResponseMetadata><RequestId>fixture</RequestId></ResponseMetadata></%[1]sResponse>`,
		action, key, r.Form.Get("RoleArn"))
}

// seen returns every key a request named, every signer and every role
// assumed so far.
func (f *s3Fake) seen() (keys, signers, assumed []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.keys), slices.Clone(f.signers), slices.Clone(f.assumed)
}

func (f *s3Fake) object(key string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.objects[key]
	return b, ok
}

func (f *s3Fake) seed(keys ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, k := range keys {
		f.objects[k] = []byte(k)
	}
}
