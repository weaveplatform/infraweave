package gcpfake

import (
	"net/http"
	"slices"
	"strconv"

	"github.com/go-chi/chi/v5"
)

// object is a Cloud Storage object's content and the IAM members that
// hold roles/storage.objectViewer on its bucket.
type object struct {
	value   []byte
	members []string
}

// AddObject registers the object name of bucket holding value, which only
// a bearer one of members names reads: serviceAccount:<email> for an
// access token impersonation issued for that account, and
// principal://…/subject/<subject>, principalSet://…/attribute.<name>/<value>
// or principalSet://…/* for a federated access token STS issued. It
// replaces an object of that name.
func (f *Fake) AddObject(bucket, name string, value []byte, members ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.objects[bucket+"/"+name] = object{value: slices.Clone(value), members: slices.Clone(members)}
}

// storageRoutes serve the JSON API's objects.get at
// /storage/v1/b/{bucket}/o/{object}.
func (f *Fake) storageRoutes(r chi.Router) {
	r.Get("/storage/v1/b/{bucket}/o/{object}", f.getObject)
}

// getObject answers objects.get as Cloud Storage does: the content with
// alt=media and the object's metadata without it, 401 UNAUTHENTICATED for
// a bearer token the fake did not issue, 404 NOT_FOUND for an object it
// does not hold and 403 PERMISSION_DENIED for a bearer no member of the
// object's bucket names. The call records the service account or the
// federated principal that read it.
func (f *Fake) getObject(w http.ResponseWriter, r *http.Request) {
	bucket, name := chi.URLParam(r, "bucket"), chi.URLParam(r, "object")
	c := Call{Action: "objects.get"}
	defer func() { f.record(c) }()
	tok := bearer(r)
	f.mu.Lock()
	email, impersonated := f.issued[tok]
	who, federated := f.principals[tok]
	o, exists := f.objects[bucket+"/"+name]
	f.mu.Unlock()
	if federated {
		c.Provider, c.Claims, c.Verified, c.Subject, c.Attributes = who.provider, who.claims, true, who.subject, who.attributes
	}
	c.ServiceAccount = email
	switch {
	case !impersonated && !federated:
		c.Status, c.Error = gcpError(w, http.StatusUnauthorized, "UNAUTHENTICATED", "Invalid Credentials")
	case !exists:
		c.Status, c.Error = gcpError(w, http.StatusNotFound, "NOT_FOUND", "No such object: "+bucket+"/"+name)
	case impersonated && !slices.Contains(o.members, "serviceAccount:"+email) || federated && !slices.ContainsFunc(o.members, who.is):
		c.Status, c.Error = gcpError(w, http.StatusForbidden, "PERMISSION_DENIED",
			"The caller does not have storage.objects.get access to the Google Cloud Storage object. "+
				"Permission 'storage.objects.get' denied on resource (or it may not exist).")
	case r.URL.Query().Get("alt") == "media":
		c.Status = http.StatusOK
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(o.value) // the client gone is its own failure
	default:
		c.Status = http.StatusOK
		writeJSON(w, http.StatusOK, map[string]any{
			"kind": "storage#object", "bucket": bucket, "name": name, "size": strconv.Itoa(len(o.value)),
		})
	}
}
