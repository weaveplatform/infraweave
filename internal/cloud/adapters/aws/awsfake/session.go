package awsfake

import (
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
)

// sessionPrefix is the path a host's role session is handed out under,
// sessionPrefix<access key ID>, as ECS's and EKS Pod Identity's agents
// hand one to AWS_CONTAINER_CREDENTIALS_FULL_URI.
const sessionPrefix = "/container-credentials/"

// sessionSecret is the secret of every host session the fake hands out.
// The fake checks no signature, and SigV4's HMAC key under FIPS 140-3
// needs at least 112 bits, which its 40 characters carry.
const sessionSecret = "host0session0secret0of0the0fake0sts00000"

// AddSession registers a session of roleARN named session as the caller
// whose requests are signed with accessKeyID, as a host's instance
// profile, task role or Pod Identity association holds one, and answers
// the URL, under base, the fake hands its credentials out at for
// AWS_CONTAINER_CREDENTIALS_FULL_URI.
func (f *Fake) AddSession(base, accessKeyID, roleARN, session string) string {
	account, name := roleParts(roleARN)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.callers[accessKeyID] = caller{
		account: account, arn: "arn:aws:sts::" + account + ":assumed-role/" + name + "/" + session,
		userID: "AROA" + random(17) + ":" + session, role: roleARN,
	}
	f.sessions[accessKeyID] = true
	return base + sessionPrefix + accessKeyID
}

// sessionRoutes hands out each host session's credentials as the
// container credentials endpoint does, valid for an hour, and 404 for an
// access key ID AddSession did not register.
func (f *Fake) sessionRoutes(r chi.Router) {
	r.Get(sessionPrefix+"{key}", func(w http.ResponseWriter, r *http.Request) {
		key := chi.URLParam(r, "key")
		f.mu.Lock()
		known := f.sessions[key]
		f.mu.Unlock()
		if !known {
			http.NotFound(w, r)
			return
		}
		writeJSON(w, map[string]string{
			"AccessKeyId": key, "SecretAccessKey": sessionSecret, "Token": random(120),
			"Expiration": time.Now().UTC().Add(time.Hour).Format(time.RFC3339),
		})
	})
}
