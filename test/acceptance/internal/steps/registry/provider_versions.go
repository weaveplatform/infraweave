package registry

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto"
	"crypto/fips140"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// providerVersionSteps make the files a provider version declares, keep
// the upload URLs its writes answer and put the files at them, as a
// publishing client does.
type providerVersionSteps struct {
	w *harness.World
	// files are the bytes of each provider file, by name.
	files map[string][]byte
	// uploads are the signed URLs kept, by name.
	uploads map[string]upload
	// keys are the signing keys generated, by name.
	keys map[string]*openpgp.Entity
}

// upload is a signed URL and the headers its PUT carries.
type upload struct {
	url     string
	headers map[string]string
}

func (s *providerVersionSteps) register(sc *godog.ScenarioContext) {
	sc.Before(func(ctx context.Context, _ *godog.Scenario) (context.Context, error) {
		s.files, s.uploads, s.keys = map[string][]byte{}, map[string]upload{}, map[string]*openpgp.Entity{}
		return ctx, nil
	})
	sc.Step(`^the provider file "(\w+)" holds '([^']*)'$`, s.file)
	sc.Step(`^the provider archive "(\w+)" holds the binary "([^"]+)"$`, s.archive)
	sc.Step(`^the answer's (sha256SumsUploadURL|sha256SumsSigUploadURL|uploadUrl) is kept as the upload "(\w+)"$`,
		s.keepUpload)
	sc.Step(`^the provider file "(\w+)"(, changed in one byte,| with one byte more)? put at the upload "(\w+)" `+
		`answers (a status below 300|a status of 400 or more|\d+)$`, s.put)
	sc.Step(`^the answer's provider version is kept as "(\w+)"$`, s.keepVersion)
	sc.Step(`^the answer's versions lists the provider versions "([^"]*)"$`, s.lists)
	sc.Step(`^a generated signing key is kept as "(\w+)" with its key ID as "(\w+)"$`, s.signingKey)
	sc.Step(`^the provider file "(\w+)" signed by the key "(\w+)" is the provider file "(\w+)"$`, s.sign)
	sc.Step(`^token "(\w+)" (drafts|publishes) the version "([\d.]+)" of the provider "(\w+)" for "([^"]+)" `+
		`signed by the key "(\w+)" through ([AB])$`, s.makeVersion)
	sc.Step(`^the answer's (download_url|shasums_url|shasums_signature_url) is `+
		`(an object store URL|a file URL of the server) that serves the provider file "([^"]+)"$`, s.serves)
	sc.Step(`^the answer is (an object store URL|a file URL of the server) that serves the provider file "([^"]+)"$`,
		s.servedBy)
	sc.Step(`^the answer's download_url is a file URL of the server, kept as "(\w+)"$`, s.keepFileURL)
	sc.Step(`^the answer's verifiedAt is a Unix second$`, s.verifiedAt)
	sc.Step(`^the answer's verificationFailure (is not empty|names "([^"]+)")$`, s.failure)
}

// keepFile keeps b as the provider file name, with its SHA-256 as
// lower-case hex under {name.sha256} and its size under {name.size}.
func (s *providerVersionSteps) keepFile(name string, b []byte) {
	sum := sha256.Sum256(b)
	s.files[name] = b
	s.w.IDs[name+".sha256"] = hex.EncodeToString(sum[:])
	s.w.IDs[name+".size"] = strconv.Itoa(len(b))
}

// file keeps text, with each {name} resolved and each \n a newline, as
// the provider file name.
func (s *providerVersionSteps) file(name, text string) error {
	s.keepFile(name, []byte(strings.ReplaceAll(s.w.Resolve(text), `\n`, "\n")))
	return nil
}

// archive keeps as the provider file name a zip archive holding one
// binary, file, whose SHA-256 is kept under {name.binary}.
func (s *providerVersionSteps) archive(name, file string) error {
	binary := []byte("#!/bin/sh\necho " + name + "\n")
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	f, err := zw.Create(file)
	if err == nil {
		_, err = f.Write(binary)
	}
	if err == nil {
		err = zw.Close()
	}
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	s.keepFile(name, b.Bytes())
	sum := sha256.Sum256(binary)
	s.w.IDs[name+".binary"] = hex.EncodeToString(sum[:])
	return nil
}

// keepUpload keeps the last answer's URL member and the headers beside it
// as the upload name.
func (s *providerVersionSteps) keepUpload(member, name string) error {
	headers := map[string]string{
		"sha256SumsUploadURL":    "sha256SumsUploadHeaders",
		"sha256SumsSigUploadURL": "sha256SumsSigUploadHeaders",
		"uploadUrl":              "uploadHeaders",
	}[member]
	var body map[string]json.RawMessage
	var u string
	var h struct {
		Entries []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"entries"`
	}
	r := s.w.Last()
	if json.Unmarshal(r.Body, &body) != nil || json.Unmarshal(body[member], &u) != nil || u == "" ||
		json.Unmarshal(body[headers], &h) != nil {
		return fmt.Errorf("%w: no %s with %s in %d %s", harness.ErrStep, member, headers, r.Status, r.Body)
	}
	up := upload{url: u, headers: map[string]string{}}
	for _, e := range h.Entries {
		up.headers[e.Key] = e.Value
	}
	s.uploads[name] = up
	return nil
}

// put PUTs the provider file name at the upload kept as at, with its
// headers and no credential, changed in its last byte or with one byte
// more as change says, and checks the store's status against want.
func (s *providerVersionSteps) put(ctx context.Context, name, change, at, want string) error {
	b, ok := s.files[name]
	up, kept := s.uploads[at]
	if !ok || !kept {
		return fmt.Errorf("%w: no provider file %q or upload %q", harness.ErrStep, name, at)
	}
	b = slices.Clone(b)
	switch change {
	case ", changed in one byte,":
		b[len(b)-1] ^= 0xff
	case " with one byte more":
		b = append(b, '\n')
	}
	// A URL under server.public_url, which no client of the scenario
	// resolves, is the fs driver's, served at the same path on A.
	target := up.url
	if path, ok := strings.CutPrefix(target, harness.PublicURL); ok {
		target = s.w.Base("A") + path
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, bytes.NewReader(b))
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	for k, v := range up.headers {
		req.Header.Set(k, v)
	}
	resp, err := s.w.SignedClient().Do(req)
	if err != nil {
		return fmt.Errorf("%w: put %s: %w", harness.ErrStep, name, err)
	}
	answer, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	got := resp.StatusCode
	var met bool
	switch want {
	case "a status below 300":
		met = got < 300
	case "a status of 400 or more":
		met = got >= 400
	default:
		met = strconv.Itoa(got) == want
	}
	if !met {
		return fmt.Errorf("%w: the PUT of %s answered %d %s, want %s", harness.ErrStep, name, got, answer, want)
	}
	return nil
}

// keepVersion keeps the ID of the provider version the last answer is,
// or holds as its version, as {name}.
func (s *providerVersionSteps) keepVersion(name string) error {
	var v struct {
		ID      string `json:"id"`
		Version struct {
			ID string `json:"id"`
		} `json:"version"`
	}
	r := s.w.Last()
	if json.Unmarshal(r.Body, &v) != nil || v.ID+v.Version.ID == "" {
		return fmt.Errorf("%w: no provider version in %d %s", harness.ErrStep, r.Status, r.Body)
	}
	s.w.IDs[name] = v.ID + v.Version.ID
	return nil
}

// lists checks that the last answer, a provider, lists the versions want
// names by number, comma-separated, in order.
func (s *providerVersionSteps) lists(want string) error {
	var p struct {
		Versions []struct {
			Number string `json:"number"`
		} `json:"versions"`
	}
	r := s.w.Last()
	if json.Unmarshal(r.Body, &p) != nil {
		return fmt.Errorf("%w: not a provider: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	got := []string{}
	for _, v := range p.Versions {
		got = append(got, v.Number)
	}
	if exp := s.w.SlugList(want); !slices.Equal(got, exp) {
		return fmt.Errorf("%w: the provider lists %q, want %q", harness.ErrStep, got, exp)
	}
	return nil
}

// signingKey generates an RSA key and keeps its public armour, escaped
// for a JSON string, under name and its long key ID under id. The key is
// generated with FIPS 140-3 enforcement lifted, since a version 4 key's
// fingerprint is its SHA-1 and the acceptance binary may run with
// fips140=only.
func (s *providerVersionSteps) signingKey(name, id string) error {
	var (
		e   *openpgp.Entity
		err error
	)
	fips140.WithoutEnforcement(func() {
		e, err = openpgp.NewEntity("Widgets "+name, "", "", &packet.Config{
			Algorithm: packet.PubKeyAlgoRSA, RSABits: 2048, DefaultHash: crypto.SHA256,
		})
	})
	if err != nil {
		return fmt.Errorf("%w: generate a key: %w", harness.ErrStep, err)
	}
	var b bytes.Buffer
	w, err := armor.Encode(&b, openpgp.PublicKeyType, nil)
	if err == nil {
		err = e.Serialize(w)
	}
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		return fmt.Errorf("%w: armour a key: %w", harness.ErrStep, err)
	}
	escaped, err := json.Marshal(b.String())
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	s.keys[name] = e
	s.w.IDs[name] = string(escaped[1 : len(escaped)-1])
	s.w.IDs[id] = e.PrimaryKey.KeyIdString()
	return nil
}

// sign keeps as the provider file as the detached signature, with
// SHA-256, that the key name makes over the provider file file, as
// GoReleaser's gpg --detach-sign does. It signs with enforcement lifted,
// as signingKey generates.
func (s *providerVersionSteps) sign(file, name, as string) error {
	e, ok := s.keys[name]
	if !ok {
		return fmt.Errorf("%w: no key %s was generated", harness.ErrStep, name)
	}
	var (
		b   bytes.Buffer
		err error
	)
	fips140.WithoutEnforcement(func() {
		err = openpgp.DetachSign(&b, e, bytes.NewReader(s.files[file]), &packet.Config{DefaultHash: crypto.SHA256})
	})
	if err != nil {
		return fmt.Errorf("%w: sign %s: %w", harness.ErrStep, file, err)
	}
	s.keepFile(as, b.Bytes())
	return nil
}

// verifiedAt checks that the last answer's verifiedAt is a Unix second.
func (s *providerVersionSteps) verifiedAt() error {
	var v struct {
		VerifiedAt *int64 `json:"verifiedAt"`
	}
	r := s.w.Last()
	if json.Unmarshal(r.Body, &v) != nil || v.VerifiedAt == nil || *v.VerifiedAt <= 0 {
		return fmt.Errorf("%w: no verifiedAt: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	return nil
}

// failure checks that the last answer's verificationFailure is set and,
// when names is not empty, names it.
func (s *providerVersionSteps) failure(_, names string) error {
	var v struct {
		VerificationFailure *string `json:"verificationFailure"`
	}
	r := s.w.Last()
	if json.Unmarshal(r.Body, &v) != nil || v.VerificationFailure == nil || *v.VerificationFailure == "" ||
		!strings.Contains(*v.VerificationFailure, names) {
		return fmt.Errorf("%w: verificationFailure does not name %q: %d %s", harness.ErrStep, names, r.Status, r.Body)
	}
	return nil
}

// makeVersion makes a draft of the provider typ numbered number, of the
// protocols 5.0 and 6.0, with a zip archive for each platform of the
// comma-separated list of os/arch pairs, its SHA256SUMS file signed by the
// key kept as key, puts every file at its URL and, when does is
// publishes, publishes it, each with token through replica. It keeps the
// version's ID as {v<number>}, and the files as the provider files
// "<number> sums", "<number> sig" and "<number> <os> <arch>".
func (s *providerVersionSteps) makeVersion(ctx context.Context, token, does, number, typ, platforms, key, replica string) error {
	send := func(path, body string, status int) error {
		if err := s.w.SendAs(ctx, `token "`+token+`"`, http.MethodPost, path, body, replica); err != nil {
			return err //nolint:wrapcheck // the harness names the request
		}
		if r := s.w.Last(); r.Status != status {
			return fmt.Errorf("%w: POST %s answered %d %s, want %d", harness.ErrStep, path, r.Status, r.Body, status)
		}
		return nil
	}
	var sums strings.Builder
	list := s.w.SlugList(platforms)
	for _, p := range list {
		o, arch, _ := strings.Cut(p, "/")
		name := number + " " + o + " " + arch
		if err := s.archive(name, "terraform-provider-"+typ+"_v"+number); err != nil {
			return err
		}
		fmt.Fprintf(&sums, "%s  terraform-provider-%s_%s_%s_%s.zip\n", s.w.IDs[name+".sha256"], typ, number, o, arch)
	}
	s.keepFile(number+" sums", []byte(sums.String()))
	if err := s.sign(number+" sums", key, number+" sig"); err != nil {
		return err
	}
	if err := send("/api/v1/terraform-provider-versions", fmt.Sprintf(`{"provider":%q,"input":{"number":%q,`+
		`"protocolVersions":["5.0","6.0"],"signingKeyId":%q,"shaSumsFileSHA":"{%[2]s sums.sha256}",`+
		`"signatureFileSHA":"{%[2]s sig.sha256}","shaSumsFileSize":{%[2]s sums.size},"signatureFileSize":{%[2]s sig.size}}}`,
		typ, number, s.keys[key].PrimaryKey.KeyIdString()), http.StatusCreated); err != nil {
		return err
	}
	if err := s.keepVersion("v" + number); err != nil {
		return err
	}
	uploads := [][2]string{{"sha256SumsUploadURL", number + " sums"}, {"sha256SumsSigUploadURL", number + " sig"}}
	for _, u := range uploads {
		if err := s.keepUpload(u[0], u[1]); err != nil {
			return err
		}
	}
	at := "/api/v1/terraform-provider-versions/" + s.w.IDs["v"+number]
	for _, p := range list {
		o, arch, _ := strings.Cut(p, "/")
		name := number + " " + o + " " + arch
		if err := send(at+"/register-platform", fmt.Sprintf(`{"os":%q,"architecture":%q,"archiveChecksum":"{%[3]s.sha256}",`+
			`"binaryChecksum":"{%[3]s.binary}","archiveSize":{%[3]s.size}}`, o, arch, name), http.StatusOK); err != nil {
			return err
		}
		if err := s.keepUpload("uploadUrl", name); err != nil {
			return err
		}
		uploads = append(uploads, [2]string{"uploadUrl", name})
	}
	for _, u := range uploads {
		if err := s.put(ctx, u[1], "", u[1], "a status below 300"); err != nil {
			return err
		}
	}
	if does == "drafts" {
		return nil
	}
	return send(at+"/publish", "", http.StatusOK)
}

// answered is the last answer's member as a URL.
func (s *providerVersionSteps) answered(member string) (string, error) {
	var body map[string]json.RawMessage
	var u string
	r := s.w.Last()
	if json.Unmarshal(r.Body, &body) != nil || json.Unmarshal(body[member], &u) != nil || u == "" {
		return "", fmt.Errorf("%w: no %s in %d %s", harness.ErrStep, member, r.Status, r.Body)
	}
	return u, nil
}

// serves checks that the last answer's member is a URL of the kind named,
// and that it answers the provider file name's bytes to a client with no
// credential.
func (s *providerVersionSteps) serves(ctx context.Context, member, kind, name string) error {
	u, err := s.answered(member)
	if err != nil {
		return err
	}
	return s.servedAt(ctx, u, kind, name)
}

// servedBy checks that the last answer is a 200 whose body is a URL of the
// kind named, and that it answers the provider file name's bytes to a
// client with no credential.
func (s *providerVersionSteps) servedBy(ctx context.Context, kind, name string) error {
	var u string
	r := s.w.Last()
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &u) != nil {
		return fmt.Errorf("%w: no URL in %d %s", harness.ErrStep, r.Status, r.Body)
	}
	return s.servedAt(ctx, u, kind, name)
}

// servedAt checks that u is a URL of the kind named, and that it answers
// the provider file name's bytes to a client with no credential.
func (s *providerVersionSteps) servedAt(ctx context.Context, u, kind, name string) error {
	own := strings.HasPrefix(u, s.w.Origin()+"/registry/files/")
	if own != (kind == "a file URL of the server") {
		return fmt.Errorf("%w: %s is not %s", harness.ErrStep, u, kind)
	}
	want, ok := s.files[name]
	if !ok {
		return fmt.Errorf("%w: no provider file %q", harness.ErrStep, name)
	}
	if path, ok := strings.CutPrefix(u, harness.PublicURL); ok {
		u = s.w.Base("A") + path
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	resp, err := s.w.SignedClient().Do(req)
	if err != nil {
		return fmt.Errorf("%w: get %s: %w", harness.ErrStep, name, err)
	}
	defer resp.Body.Close()
	got, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK || !bytes.Equal(got, want) {
		return fmt.Errorf("%w: the URL of %s answered %d and %d bytes, want 200 and its %d: %w",
			harness.ErrStep, name, resp.StatusCode, len(got), len(want), err)
	}
	return nil
}

// keepFileURL checks that the last answer's download_url is a file URL of
// the server and keeps its path as name, for a request to name it.
func (s *providerVersionSteps) keepFileURL(name string) error {
	u, err := s.answered("download_url")
	if err != nil {
		return err
	}
	path, ok := strings.CutPrefix(u, s.w.Origin())
	if !ok || !strings.HasPrefix(path, "/registry/files/") {
		return fmt.Errorf("%w: %s is no file URL of the server", harness.ErrStep, u)
	}
	s.w.IDs[name] = path
	return nil
}
