package http_test

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/gen/api"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/platform/objectstore/blobs"
	registryhttp "github.com/weaveplatform/infraweave/internal/registry/internal/adapters/http"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/registry/internal/core/provider"
)

// faultyProviders is providers counting each call in f.
type faultyProviders struct {
	*providers

	f *faults
}

func (s *faultyProviders) Provider(ctx context.Context, acct kernel.AccountID, typ string, lock port.Lock) (port.Provider, error) {
	if err := s.f.call(); err != nil {
		return port.Provider{}, err
	}
	return s.providers.Provider(ctx, acct, typ, lock)
}

func (s *faultyProviders) DeleteProvider(ctx context.Context, acct kernel.AccountID, typ string, prior int64) error {
	if err := s.f.call(); err != nil {
		return err
	}
	return s.providers.DeleteProvider(ctx, acct, typ, prior)
}

// providerVersions keeps the versions and platforms of one account in
// memory, counting each call in f.
type providerVersions struct {
	rows      []port.ProviderVersion
	platforms []port.ProviderPlatform
	f         *faults
}

func (s *providerVersions) find(match func(port.ProviderVersion) bool) (port.ProviderVersion, error) {
	if err := s.f.call(); err != nil {
		return port.ProviderVersion{}, err
	}
	if i := slices.IndexFunc(s.rows, match); i >= 0 {
		return s.rows[i], nil
	}
	return port.ProviderVersion{}, port.ErrNotFound
}

func (s *providerVersions) CreateProviderVersion(_ context.Context, v port.ProviderVersion) error {
	if err := s.f.call(); err != nil {
		return err
	}
	if slices.ContainsFunc(s.rows, func(r port.ProviderVersion) bool { return r.Number == v.Number }) {
		return port.ErrExists
	}
	s.rows = append(s.rows, v)
	return nil
}

func (s *providerVersions) ProviderVersion(_ context.Context, _ kernel.AccountID, id kernel.ULID, _ port.Lock) (port.ProviderVersion, error) {
	return s.find(func(v port.ProviderVersion) bool { return v.ID == id })
}

func (s *providerVersions) ProviderVersionByNumber(_ context.Context, _ kernel.AccountID, _, number string) (port.ProviderVersion, error) {
	return s.find(func(v port.ProviderVersion) bool { return v.Number == number })
}

func (s *providerVersions) ProviderVersionsOf(context.Context, kernel.AccountID, string) ([]port.ProviderVersion, error) {
	return slices.Clone(s.rows), s.f.call()
}

func (s *providerVersions) WriteProviderVersion(_ context.Context, v port.ProviderVersion, prior int64) error {
	if err := s.f.call(); err != nil {
		return err
	}
	for i, r := range s.rows {
		if r.ID == v.ID && r.Version == prior {
			s.rows[i] = v
			return nil
		}
	}
	return kernel.ErrStale
}

func (s *providerVersions) DeleteProviderVersion(_ context.Context, _ kernel.AccountID, id kernel.ULID, _ int64) error {
	s.rows = slices.DeleteFunc(s.rows, func(v port.ProviderVersion) bool { return v.ID == id })
	s.platforms = slices.DeleteFunc(s.platforms, func(p port.ProviderPlatform) bool { return p.Version == id })
	return s.f.call()
}

func (s *providerVersions) Platforms(_ context.Context, _ kernel.AccountID, id kernel.ULID) ([]port.ProviderPlatform, error) {
	out := []port.ProviderPlatform{}
	for _, p := range s.platforms {
		if p.Version == id {
			out = append(out, p)
		}
	}
	return out, s.f.call()
}

func (s *providerVersions) PutPlatform(_ context.Context, p port.ProviderPlatform) error {
	s.platforms = slices.DeleteFunc(s.platforms, func(r port.ProviderPlatform) bool {
		return r.Version == p.Version && r.OS == p.OS && r.Arch == p.Arch
	})
	s.platforms = append(s.platforms, p)
	return s.f.call()
}

func (s *providerVersions) PurgeProviderVersions(_ context.Context, _ kernel.AccountID, batch int) ([]string, bool, error) {
	n := min(batch, len(s.rows))
	keys := make([]string, 0, 2*n)
	for _, v := range s.rows[:n] {
		keys = append(keys, v.Sums.Key, v.Signature.Key)
	}
	s.rows = s.rows[n:]
	return keys, n == 0, s.f.call()
}

// signingKeys resolves every key ID to key, counting each call in f.
type signingKeys struct {
	key port.GPGKey
	f   *faults
}

func (k *signingKeys) Resolve(context.Context, kernel.AccountID, string) (port.GPGKey, error) {
	return k.key, k.f.call()
}

// versionFiles is an object store that has every declared upload's
// bytes unless absent, counting each call in f.
type versionFiles struct {
	live    map[string]bool
	deleted []string
	absent  bool
	f       *faults
}

func (o *versionFiles) Begin(context.Context, objectstore.Name, string, int64, []byte) error {
	return o.f.call()
}

func (o *versionFiles) SignPut(_ context.Context, _ objectstore.Name, key string, _ int64, _ []byte) (objectstore.Signed, error) {
	return objectstore.Signed{
		URL: "https://store.example.com/" + key, Header: http.Header{"X-Checksum": {"sum"}},
	}, o.f.call()
}

func (o *versionFiles) Delete(_ context.Context, _ objectstore.Name, key string) error {
	o.deleted = append(o.deleted, key)
	return o.f.call()
}

func (o *versionFiles) Keep(context.Context, objectstore.Name, string) error { return o.f.call() }

func (o *versionFiles) CommitUpload(_ context.Context, _ objectstore.Name, key string) (objectstore.Object, error) {
	if err := o.f.call(); err != nil {
		return objectstore.Object{}, err
	}
	if o.absent {
		return objectstore.Object{}, blobs.ErrNotUploaded
	}
	o.live[key] = true
	return objectstore.Object{}, nil
}

func (o *versionFiles) Live(_ context.Context, _ objectstore.Name, key string) (bool, error) {
	return o.live[key], o.f.call()
}

func (o *versionFiles) Open(context.Context, objectstore.Name, string) (io.ReadCloser, error) {
	if err := o.f.call(); err != nil {
		return nil, err
	}
	return io.NopCloser(&faultyReader{r: bytes.NewReader([]byte("unsigned")), f: o.f}), nil
}

// faultyReader counts its first read in f, so an object whose transfer
// breaks after it opened is one of the failures.
type faultyReader struct {
	r    io.Reader
	read bool
	f    *faults
}

func (r *faultyReader) Read(p []byte) (int, error) {
	if !r.read {
		r.read = true
		if err := r.f.call(); err != nil {
			return 0, err
		}
	}
	return r.r.Read(p) //nolint:wrapcheck // the bytes' own EOF
}

// checksum is a SHA-256 as hex.
var checksum = strings.Repeat("ab", 32)

// versionFixture is a server over the provider widgets of the space team
// with its versions, whose service svc is.
type versionFixture struct {
	srv   registryhttp.Server
	svc   *provider.Versions
	store *providerVersions
	files *versionFiles
	keys  *signingKeys
}

func newVersionFixture(f *faults) *versionFixture {
	access := &faultyAccess{top: kernel.NewULID(), team: kernel.NewULID(), f: f}
	rows := &faultyProviders{providers: &providers{rows: map[string]port.Provider{
		"widgets": {Type: "widgets", Space: access.team, Version: 1},
	}}, f: f}
	out := &versionFixture{
		store: &providerVersions{f: f}, files: &versionFiles{live: map[string]bool{}, f: f},
		keys: &signingKeys{key: port.GPGKey{ID: kernel.NewULID(), KeyID: "B50361E549F7E95C"}, f: f},
	}
	out.svc = provider.NewVersions(provider.VersionDeps{
		Store: out.store, Providers: rows, DB: db{}, Keys: out.keys, Authz: access, Objects: out.files,
		MaxSums: 1 << 10, MaxArchive: 1 << 10,
	})
	svc := provider.New(provider.Deps{Store: rows, DB: db{}, Spaces: access, Authz: access}).WithVersions(out.svc)
	out.srv = registryhttp.New(nil, access, access, &faultyAccounts{f: f}, registryhttp.Attached{}, "registry.example.com").
		WithProviders(svc).WithProviderVersions(out.svc)
	return out
}

func (v *versionFixture) create(ctx context.Context, number string) (api.NewTerraformProviderVersion, error) {
	res, err := v.srv.TerraformProviderVersionCreate(ctx, api.TerraformProviderVersionCreateRequestObject{
		Body: &api.TerraformProviderVersionCreateRequest{Provider: "widgets", Input: api.TerraformProviderVersionInput{
			Number: number, ProtocolVersions: []string{"5.0"}, SigningKeyId: "B50361E549F7E95C",
			ShaSumsFileSHA: checksum, ShaSumsFileSize: 8, SignatureFileSHA: checksum, SignatureFileSize: 8,
		}},
	})
	if err != nil {
		return api.NewTerraformProviderVersion{}, err //nolint:wrapcheck // the handler's answer
	}
	return res.(api.TerraformProviderVersionCreate201JSONResponse).Body, nil
}

func (v *versionFixture) register(ctx context.Context, id, sum string) error {
	_, err := v.srv.TerraformProviderVersionRegisterPlatformV2(ctx, api.TerraformProviderVersionRegisterPlatformV2RequestObject{
		TerraformProviderVersionId: id, Body: &api.TerraformProviderVersionPlatformInput{
			Os: "linux", Architecture: "amd64", ArchiveChecksum: sum, ArchiveSize: 8, BinaryChecksum: checksum,
		},
	})
	return err //nolint:wrapcheck // the handler's answer
}

func (v *versionFixture) publish(ctx context.Context, id string) (api.TerraformProviderVersion, error) {
	res, err := v.srv.TerraformProviderVersionPublish(ctx, api.TerraformProviderVersionPublishRequestObject{TerraformProviderVersionId: id})
	if err != nil {
		return api.TerraformProviderVersion{}, err //nolint:wrapcheck // the handler's answer
	}
	return res.(api.TerraformProviderVersionPublish200JSONResponse).Body, nil
}

func (v *versionFixture) verify(ctx context.Context, id string) (api.TerraformProviderVersion, error) {
	res, err := v.srv.TerraformProviderVersionVerify(ctx, api.TerraformProviderVersionVerifyRequestObject{TerraformProviderVersionId: id})
	if err != nil {
		return api.TerraformProviderVersion{}, err //nolint:wrapcheck // the handler's answer
	}
	return res.(api.TerraformProviderVersionVerify200JSONResponse).Body, nil
}

// operations are every handler's call on the version id, by operation.
func (v *versionFixture) operations(ctx context.Context, id string) map[string]func() error {
	result := func(_ any, err error) error { return err }
	return map[string]func() error{
		"Create":   func() error { return result(v.create(ctx, "2.0.0")) },
		"Register": func() error { return v.register(ctx, id, strings.Repeat("cd", 32)) },
		"Read": func() error {
			return result(v.srv.TerraformProviderVersion(ctx, api.TerraformProviderVersionRequestObject{
				TerraformProviderId: "widgets", Params: api.TerraformProviderVersionParams{Number: "1.0.0"},
			}))
		},
		"Update": func() error {
			return result(v.srv.TerraformProviderVersionUpdate(ctx, api.TerraformProviderVersionUpdateRequestObject{
				TerraformProviderVersionId: id, Body: &api.TerraformProviderVersionUpdateRequest{Description: "First"},
			}))
		},
		"Patch": func() error {
			return result(v.srv.TerraformProviderVersionPatch(ctx, api.TerraformProviderVersionPatchRequestObject{
				TerraformProviderVersionId: id, Body: &api.MergePatch{"description": "First"},
			}))
		},
		"Delete": func() error {
			return result(v.srv.TerraformProviderVersionDelete(ctx, api.TerraformProviderVersionDeleteRequestObject{TerraformProviderVersionId: id}))
		},
		"Publish": func() error { return result(v.publish(ctx, id)) },
		"Verify":  func() error { return result(v.verify(ctx, id)) },
		"Revoke": func() error {
			return result(v.srv.TerraformProviderVersionRevoke(ctx, api.TerraformProviderVersionRevokeRequestObject{TerraformProviderVersionId: id}))
		},
	}
}

// drafted is a fixture whose version 1.0.0 is a draft with one platform,
// published too when published is set, and the version's ID.
func drafted(t *testing.T, f *faults, published bool) (*versionFixture, string) {
	t.Helper()
	ctx := signedIn(t)
	v := newVersionFixture(f)
	created, err := v.create(ctx, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	id := created.Version.Id
	if err := v.register(ctx, id, checksum); err != nil {
		t.Fatal(err)
	}
	if published {
		if _, err := v.publish(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	return v, id
}

// TestUnitProviderVersionFailures checks that each provider version
// operation answers the failure of any call it makes of its stores, its
// key service, its object store or the access domain, as do the reads
// and the delete of a provider that has versions, an account's purge and
// the subject resolution of a version.
func TestUnitProviderVersionFailures(t *testing.T) {
	t.Parallel()
	operations := map[string]func(*testing.T, *faults) func() error{
		"Provider": func(t *testing.T, f *faults) func() error {
			v, _ := drafted(t, f, true)
			return func() error {
				_, err := v.srv.TerraformProvider(signedIn(t), api.TerraformProviderRequestObject{TerraformProviderId: "widgets"})
				return err //nolint:wrapcheck // the handler's answer
			}
		},
		"ProviderDelete": func(t *testing.T, f *faults) func() error {
			v, _ := drafted(t, f, true)
			return func() error {
				_, err := v.srv.TerraformProviderDelete(signedIn(t), api.TerraformProviderDeleteRequestObject{TerraformProviderId: "widgets"})
				return err //nolint:wrapcheck // the handler's answer
			}
		},
		"Purge": func(t *testing.T, f *faults) func() error {
			v, _ := drafted(t, f, false)
			return func() error { return v.svc.Purge(t.Context(), kernel.NewAccountID(), 1) }
		},
		"SpaceOf": func(t *testing.T, f *faults) func() error {
			v, id := drafted(t, f, false)
			return func() error {
				_, err := v.svc.SpaceOf(t.Context(), kernel.NewAccountID(), id)
				return err //nolint:wrapcheck // the service's answer
			}
		},
	}
	for name := range newVersionFixture(&faults{}).operations(t.Context(), "") {
		operations["Version"+name] = func(t *testing.T, f *faults) func() error {
			v, id := drafted(t, f, name == "Revoke")
			return v.operations(signedIn(t), id)[name]
		}
	}
	sweep(t, operations)
}

// TestUnitProviderVersionProblems checks that each version operation
// answers 401 with no principal, and 404 for a version the account
// lacks and for an ID that is no version's.
func TestUnitProviderVersionProblems(t *testing.T) {
	t.Parallel()
	v, id := drafted(t, &faults{}, false)
	for name, call := range v.operations(t.Context(), id) {
		if got := status(call()); got != http.StatusUnauthorized {
			t.Errorf("%s with no principal answers %d, want 401", name, got)
		}
	}
	ctx := signedIn(t)
	for _, absent := range []string{kernel.NewULID().String(), "not-an-id"} {
		for name, call := range v.operations(ctx, absent) {
			if name == "Create" || name == "Read" {
				continue
			}
			if got := status(call()); got != http.StatusNotFound {
				t.Errorf("%s of %s answers %d, want 404", name, absent, got)
			}
		}
	}
	if _, err := v.create(ctx, "1.0.0"); status(err) != http.StatusConflict {
		t.Errorf("a second 1.0.0 = %v, want 409", err)
	}
}

// TestUnitProviderVersionFiles checks what a version's files decide: a
// platform declared again as another archive deletes the first upload; a
// publish of a version whose files are not uploaded answers 409 and
// leaves it a draft; verifying it records which file is missing instead
// of refusing; and a file that is no signature fails verification.
func TestUnitProviderVersionFiles(t *testing.T) {
	t.Parallel()
	ctx := signedIn(t)
	v, id := drafted(t, &faults{}, false)
	first := v.store.platforms[0].Archive.Key
	if err := v.register(ctx, id, checksum); err != nil || v.store.platforms[0].Archive.Key != first || len(v.files.deleted) != 0 {
		t.Errorf("the same platform again = %v, upload %s, deleting %v; want the first upload kept", err, v.store.platforms[0].Archive.Key, v.files.deleted)
	}
	if err := v.register(ctx, id, strings.Repeat("cd", 32)); err != nil || !slices.Equal(v.files.deleted, []string{first}) {
		t.Errorf("another archive = %v, deleting %v; want the first upload deleted", err, v.files.deleted)
	}

	v.files.absent = true
	if _, err := v.publish(ctx, id); status(err) != http.StatusConflict || v.store.rows[0].Status != string(provider.Draft) {
		t.Errorf("publish with no file uploaded = %v, leaving %s; want 409 and a draft", err, v.store.rows[0].Status)
	}
	got, err := v.verify(ctx, id)
	if err != nil || got.VerifiedAt != nil || got.VerificationFailure == nil ||
		!strings.Contains(*got.VerificationFailure, "terraform-provider-widgets_1.0.0_SHA256SUMS is not uploaded") {
		t.Errorf("verify with no file uploaded = %+v, %v; want the missing file named", got, err)
	}

	v.files.absent = false
	got, err = v.verify(ctx, id)
	if err != nil || got.VerifiedAt != nil || got.VerificationFailure == nil || strings.Contains(*got.VerificationFailure, "not uploaded") {
		t.Errorf("verify of a file that is no signature = %+v, %v; want a signature failure", got, err)
	}
}

// TestUnitProviderVersionInput checks that a version signed by a revoked
// key and a file over its limit are refused at their members, before
// anything is stored.
func TestUnitProviderVersionInput(t *testing.T) {
	t.Parallel()
	ctx := signedIn(t)
	v := newVersionFixture(&faults{})
	revoked := time.Now()
	v.keys.key.RevokedAt = &revoked
	if _, err := v.create(ctx, "1.0.0"); !refusedAt(err, "/input/signingKeyId") {
		t.Errorf("a version signed by a revoked key = %v, want it refused at signingKeyId", err)
	}
	v.keys.key.RevokedAt = nil
	_, err := v.svc.Create(ctx, kernel.Principal{AccountID: kernel.NewAccountID()}, "widgets", provider.VersionInput{
		Number: "1.0.0", SumsSHA256: checksum, SumsSize: 1 << 20,
		SignatureSHA256: checksum, SignatureSize: provider.MaxSignatureSize + 1,
	})
	if !refusedAt(err, "/input/shaSumsFileSize", "/input/signatureFileSize") {
		t.Errorf("files over their limits = %v, want both sizes refused", err)
	}
	if len(v.store.rows) != 0 {
		t.Errorf("a refused create stored %+v", v.store.rows)
	}
}
