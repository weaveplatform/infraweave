package entrafake

import (
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
)

// StorageScope is the scope of the tokens Azure Storage takes, which a
// client asks Entra ID for as the resource's .default.
const StorageScope = "https://storage.azure.com/.default"

// blob is a blob's content and the clients, by their client ID, that hold
// Storage Blob Data Reader on its container.
type blob struct {
	value   []byte
	readers []string
}

// AddBlob registers the blob name of container holding value, which only
// a token Entra ID issued for StorageScope to one of the client IDs
// readers reads, replacing a blob of that name.
func (f *Fake) AddBlob(container, name string, value []byte, readers ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.blobs[container+"/"+name] = blob{value: slices.Clone(value), readers: slices.Clone(readers)}
}

// GrantBlob adds the client ID reader to those that read the blob name of
// container, as an assignment of Storage Blob Data Reader on its container
// to the client's service principal does, and reports whether the fake
// holds the blob.
func (f *Fake) GrantBlob(container, name, reader string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.blobs[container+"/"+name]
	if ok && !slices.Contains(b.readers, reader) {
		b.readers = append(b.readers, reader)
		f.blobs[container+"/"+name] = b
	}
	return ok
}

// storageRoutes serve Get Blob at /blob/{container}/{name}.
func (f *Fake) storageRoutes(r chi.Router) {
	r.Get("/blob/{container}/{name}", f.getBlob)
}

// getBlob answers Get Blob as Azure Storage does with Entra ID
// authorization: 400 MissingRequiredHeader without x-ms-version, 401
// NoAuthenticationInformation without a bearer token and
// InvalidAuthenticationInfo for one the fake did not issue for
// StorageScope, 404 BlobNotFound for a blob it does not hold, and 403
// AuthorizationPermissionMismatch for a token of a client that is no
// reader of it. The call records the client and the error code.
func (f *Fake) getBlob(w http.ResponseWriter, r *http.Request) {
	c := Call{Method: r.Method, Path: r.URL.Path}
	defer func() { f.record(c) }()
	if r.Header.Get("x-ms-version") == "" {
		c.Status, c.Error = storageError(w, http.StatusBadRequest, "MissingRequiredHeader")
		return
	}
	tok, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !found {
		c.Status, c.Error = storageError(w, http.StatusUnauthorized, "NoAuthenticationInformation")
		return
	}
	f.mu.Lock()
	who, issued := f.tokens[tok]
	b, exists := f.blobs[chi.URLParam(r, "container")+"/"+chi.URLParam(r, "name")]
	f.mu.Unlock()
	c.Client, c.Tenant, c.Scope = who.client, who.tenant, who.scope
	switch {
	case !issued || who.scope != StorageScope:
		c.Status, c.Error = storageError(w, http.StatusUnauthorized, "InvalidAuthenticationInfo")
	case !exists:
		c.Status, c.Error = storageError(w, http.StatusNotFound, "BlobNotFound")
	case !slices.Contains(b.readers, who.client):
		c.Status, c.Error = storageError(w, http.StatusForbidden, "AuthorizationPermissionMismatch")
	default:
		c.Status = http.StatusOK
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("x-ms-blob-type", "BlockBlob")
		_, _ = w.Write(b.value) // the client gone is its own failure
	}
}

// storageError answers Azure Storage's XML error shape with code, which
// the x-ms-error-code header names too.
func storageError(w http.ResponseWriter, status int, code string) (int, string) {
	w.Header().Set("Content-Type", "application/xml")
	w.Header().Set("x-ms-error-code", code)
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?><Error><Code>` + code + `</Code>` + // the client gone is its own failure
		`<Message>` + code + `</Message></Error>`))
	return status, code
}
