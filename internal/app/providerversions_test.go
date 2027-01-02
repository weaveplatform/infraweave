package app

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/weaveplatform/infraweave/internal/app/config"
	"github.com/weaveplatform/infraweave/internal/kernel"
	opapi "github.com/weaveplatform/infraweave/internal/platform/gen/operator"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/blobs"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/objectstoretest"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
	"github.com/weaveplatform/infraweave/internal/platform/sql/sqltest"
	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
)

// providerServer is the composed API on a database of its own, with the
// object store on a bucket of one driver's emulator, and a space admin's
// token in an account that publishes provider versions.
type providerServer struct {
	url    string
	token  string
	space  string
	q      *pgxpool.Pool
	reaper *blobs.Reaper
}

func newProviderServer(t *testing.T, driver string) providerServer {
	t.Helper()
	ctx := t.Context()
	db := sqltest.Open(t)
	q := db.Primary()
	keys := testKeyring(t, q)
	c := objectstore.Defaults()
	c.Driver = driver
	var b objectstore.Bucket
	switch driver {
	case objectstore.DriverS3:
		b = objectstoretest.S3(t, "modules")
	case objectstore.DriverGCS:
		b = objectstoretest.GCS(t, "modules")
	default:
		b = objectstoretest.AzureBlob(t, "modules")
	}
	store, err := objectstore.New(c, func(string) (objectstore.Bucket, error) { return b, nil })
	if err != nil {
		t.Fatal(err)
	}
	objects := blobs.New(q, queue.New(q), objectstore.WriterOnly(store), keys, c)
	d, err := newDomains(unmetered, config.Defaults(), db, keys, objects, nil, testEvents(t, q), discard())
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Features.Seed(ctx); err != nil {
		t.Fatal(err)
	}
	op := kernel.WithPrincipal(ctx, kernel.Principal{Kind: kernel.PrincipalOperator, Source: "api", Identity: "key"})
	if _, err := d.Access.OperatorAPI().OrganizationCreate(op, opapi.OrganizationCreateRequestObject{
		Body: &opapi.OrganizationCreateInput{
			Slug: "widgets", Name: "Widgets", Account: opapi.AccountInput{Slug: "widgets", Name: "Widgets"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	key, secret := kernel.NewULID(), "iwk_"+strings.Repeat("p", 43)
	hash := sha256.Sum256([]byte(secret))
	var space string
	if err := q.QueryRow(ctx, `WITH a AS (SELECT id FROM accounts WHERE slug = 'widgets'),
		k AS (INSERT INTO api_keys (account_id, id, name, type, secret_hash, creator)
			SELECT id, $1, 'publisher', 'SECRET', $2, 'test' FROM a),
		b AS (INSERT INTO role_bindings (account_id, id, actor_kind, actor_id, role_id, space_id,
				origin, created_by)
			SELECT a.id, gen_random_uuid(), 'api_key', $1, r.id, s.id, 'binding', 'test'
			FROM a JOIN roles r ON r.account_id = a.id AND r.slug = 'space-admin'
			JOIN spaces s ON s.account_id = a.id AND s.parent_id IS NULL)
		SELECT s.slug FROM a JOIN spaces s ON s.account_id = a.id AND s.parent_id IS NULL`,
		key, hash[:]).Scan(&space); err != nil {
		t.Fatal(err)
	}
	sc := config.Defaults().Server
	server := httptest.NewServer(API(discard(), sc, memory(sc), d, Platform{}, Blobs{Objects: objects}))
	t.Cleanup(server.Close)
	s := providerServer{url: server.URL, space: space, q: q, reaper: blobs.NewReaper(q, queue.New(q), store)}
	status, body := s.call(t, http.MethodPost, "/auth/token", map[string]string{"id": key.String(), "secret": secret})
	var token struct {
		JWT string `json:"jwt"`
	}
	if json.Unmarshal(body, &token) != nil || token.JWT == "" {
		t.Fatalf("the key's token = %d %s", status, body)
	}
	s.token = token.JWT
	return s
}

// call sends body as JSON to the API's path with the server's token, if
// it has one, and answers the status and body.
func (s providerServer) call(t *testing.T, method, path string, body any) (int, []byte) {
	t.Helper()
	var raw []byte
	if body != nil {
		var err error
		if raw, err = json.Marshal(body); err != nil {
			t.Fatal(err)
		}
	}
	req, err := http.NewRequestWithContext(t.Context(), method, s.url+BaseURL+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if s.token != "" {
		req.Header.Set("Authorization", "Bearer "+s.token)
	}
	return sendRequest(t, req)
}

// sendRequest sends req and answers the status and body.
func sendRequest(t *testing.T, req *http.Request) (int, []byte) {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var b bytes.Buffer
	if _, err := b.ReadFrom(resp.Body); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, b.Bytes()
}

// upload is a signed URL a provider version's file goes to, with the
// headers its request carries.
type upload struct {
	URL     string `json:"url"`
	Headers struct {
		Entries []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"entries"`
	} `json:"headers"`
}

// put sends body to u and answers the status.
func (u upload) put(t *testing.T, body []byte) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, u.URL, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range u.Headers.Entries {
		req.Header.Set(h.Key, h.Value)
	}
	status, _ := sendRequest(t, req)
	return status
}

func sumOf(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// draft creates number of the server's provider widgets with sums and
// sig, uploaded, and answers its ID.
func (s providerServer) draft(t *testing.T, number string, sums, sig []byte) string {
	t.Helper()
	status, body := s.call(t, http.MethodPost, "/terraform-provider-versions", map[string]any{
		"provider": "widgets",
		"input": map[string]any{
			"number": number, "protocolVersions": []string{"6.0"}, "signingKeyId": "B50361E549F7E95C",
			"shaSumsFileSHA": sumOf(sums), "shaSumsFileSize": len(sums),
			"signatureFileSHA": sumOf(sig), "signatureFileSize": len(sig),
		},
	})
	var created struct {
		Version struct {
			ID string `json:"id"`
		} `json:"version"`
		Sums     string          `json:"sha256SumsUploadURL"` //nolint:tagliatelle // the API's member
		SumsHead json.RawMessage `json:"sha256SumsUploadHeaders"`
		Sig      string          `json:"sha256SumsSigUploadURL"` //nolint:tagliatelle // the API's member
		SigHead  json.RawMessage `json:"sha256SumsSigUploadHeaders"`
	}
	if status != http.StatusCreated || json.Unmarshal(body, &created) != nil {
		t.Fatalf("a draft = %d %s", status, body)
	}
	for _, f := range []struct {
		url     string
		headers json.RawMessage
		body    []byte
	}{{created.Sums, created.SumsHead, sums}, {created.Sig, created.SigHead, sig}} {
		u := upload{URL: f.url}
		if err := json.Unmarshal(f.headers, &u.Headers); err != nil {
			t.Fatal(err)
		}
		if got := u.put(t, f.body); got >= 300 {
			t.Fatalf("a checksum file's upload = %d", got)
		}
	}
	return created.Version.ID
}

// platform registers linux/amd64 on version id with archive declared and
// answers its upload.
func (s providerServer) platform(t *testing.T, id string, archive []byte) upload {
	t.Helper()
	status, body := s.call(t, http.MethodPost, "/terraform-provider-versions/"+id+"/register-platform", map[string]any{
		"os": "linux", "architecture": "amd64", "archiveChecksum": sumOf(archive),
		"binaryChecksum": sumOf([]byte("binary")), "archiveSize": len(archive),
	})
	var out struct {
		URL     string          `json:"uploadUrl"`
		Headers json.RawMessage `json:"uploadHeaders"`
	}
	if status != http.StatusOK || json.Unmarshal(body, &out) != nil {
		t.Fatalf("a platform = %d %s", status, body)
	}
	u := upload{URL: out.URL}
	if err := json.Unmarshal(out.Headers, &u.Headers); err != nil {
		t.Fatal(err)
	}
	return u
}

// publish publishes version id and answers the status and the problem's
// detail, if any.
func (s providerServer) publish(t *testing.T, id string) (int, string) {
	t.Helper()
	status, body := s.call(t, http.MethodPost, "/terraform-provider-versions/"+id+"/publish", nil)
	var p struct {
		Type   string `json:"type"`
		Detail string `json:"detail"`
	}
	_ = json.Unmarshal(body, &p)
	if status >= 300 && !strings.HasSuffix(p.Type, "invalid-state") {
		t.Errorf("publish = %d %s, want 200 or 409 invalid-state", status, body)
	}
	return status, p.Detail
}

// status is the status of version number of widgets.
func (s providerServer) status(t *testing.T, number string) string {
	t.Helper()
	code, body := s.call(t, http.MethodGet, "/terraform-providers/widgets/version?number="+number, nil)
	var v struct {
		Status string `json:"status"`
	}
	if code != http.StatusOK || json.Unmarshal(body, &v) != nil {
		t.Fatalf("version %s = %d %s", number, code, body)
	}
	return v.Status
}

// take is what a signed upload does with a body that is not the one
// declared: refuses it, takes it, or either.
type take int

const (
	refused take = iota
	taken
	either
)

// TestAccProviderVersionsOnEveryStore publishes a provider version on
// each object store driver's emulator through the composed API. A signed
// URL on S3 binds the archive's length and SHA-256, so other bytes and a
// longer body are refused at the upload; Cloud Storage binds the length
// alone and Blob Storage neither, so publishing commits each file, reads
// back what the URL did not bind, and refuses a mismatch with 409
// invalid-state naming the archive, the version staying a draft.
// fake-gcs-server checks no signed header, so on it a longer body may
// reach the bucket; publishing then refuses it in the same way. A draft
// whose uploads are past blob.expire's 24 hours still publishes.
//
// ref: decision 0005 § "Object storage"; decision 0014 § "Provider versions"; DV-053
func TestAccProviderVersionsOnEveryStore(t *testing.T) {
	armor, err := repofiles.Read(t, "internal/registry/core/gpg/testdata/subkey-signs.asc")
	if err != nil {
		t.Fatal(err)
	}
	archive := []byte("an archive of widgets 1.2.0 for linux on amd64")
	name := "terraform-provider-widgets_1.2.0_linux_amd64.zip"
	sums := fmt.Appendf(nil, "%s  %s\n", sumOf(archive), name)
	sig := []byte("bytes no key made")
	other := bytes.ToUpper(archive)
	longer := append(append([]byte{}, archive...), '!')
	for _, c := range []struct {
		driver        string
		other, longer take // what the upload does with the body
	}{
		{objectstore.DriverS3, refused, refused},
		{objectstore.DriverGCS, taken, either},
		{objectstore.DriverAzureBlob, taken, taken},
	} {
		t.Run(c.driver, func(t *testing.T) {
			s := newProviderServer(t, c.driver)
			if code, body := s.call(t, http.MethodPost, "/terraform-providers",
				map[string]string{"type": "widgets", "space": s.space}); code != http.StatusCreated {
				t.Fatalf("the provider = %d %s", code, body)
			}
			if code, body := s.call(t, http.MethodPost, "/gpg-keys",
				map[string]string{"name": "release", "asciiArmor": string(armor)}); code != http.StatusCreated {
				t.Fatalf("the key = %d %s", code, body)
			}
			id := s.draft(t, "1.2.0", sums, sig)
			u := s.platform(t, id, archive)
			for _, body := range []struct {
				what  string
				bytes []byte
				takes take
			}{{"other bytes of its length", other, c.other}, {"a body one byte longer", longer, c.longer}} {
				code := u.put(t, body.bytes)
				switch {
				case body.takes == refused && code < 400:
					t.Errorf("%s at the archive's upload = %d, want a refusal", body.what, code)
				case body.takes == taken && code >= 300:
					t.Errorf("%s at the archive's upload = %d, want it taken", body.what, code)
				case code < 300:
					if code, detail := s.publish(t, id); code != http.StatusConflict || !strings.Contains(detail, name) {
						t.Errorf("publishing %s = %d %q, want 409 naming %s", body.what, code, detail, name)
					}
					if got := s.status(t, "1.2.0"); got != "DRAFT" {
						t.Errorf("after publishing %s the version is %s, want DRAFT", body.what, got)
					}
				}
			}
			if code := u.put(t, archive); code >= 300 {
				t.Fatalf("the declared archive's upload = %d", code)
			}
			if code, detail := s.publish(t, id); code != http.StatusOK {
				t.Errorf("publishing the declared bytes = %d %q, want 200", code, detail)
			}

			aged := s.draft(t, "1.3.0", sums, sig)
			if _, err := s.q.Exec(t.Context(), `UPDATE blob_objects
				SET created_at = now() - interval '25 hours' WHERE state = 'pending'`); err != nil {
				t.Fatal(err)
			}
			if _, err := s.reaper.Expire(t.Context(), 100); err != nil {
				t.Fatal(err)
			}
			if code, detail := s.publish(t, aged); code != http.StatusOK {
				t.Errorf("publishing a draft past blob.expire = %d %q, want 200", code, detail)
			}
		})
	}
}
