package registry

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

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
}

// upload is a signed URL and the headers its PUT carries.
type upload struct {
	url     string
	headers map[string]string
}

func (s *providerVersionSteps) register(sc *godog.ScenarioContext) {
	sc.Before(func(ctx context.Context, _ *godog.Scenario) (context.Context, error) {
		s.files, s.uploads = map[string][]byte{}, map[string]upload{}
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
