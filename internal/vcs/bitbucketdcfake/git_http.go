package bitbucketdcfake

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
)

func (f *Fake) gitRoutes(r chi.Router) {
	r.Get("/scm/{project}/{slug}.git/info/refs", f.gitHTTP)
	r.Post("/scm/{project}/{slug}.git/git-upload-pack", f.gitHTTP)
}

// gitHTTP admits the token's own user, named as the basic-auth username,
// to a repository it holds a role on; the project key matches in any
// case, as Bitbucket's does.
func (f *Fake) gitHTTP(w http.ResponseWriter, r *http.Request) {
	username, password, basic := r.BasicAuth()
	f.mu.Lock()
	user := f.tokens[password]
	if !basic || user == nil || username == "" {
		f.mu.Unlock()
		w.Header().Set("WWW-Authenticate", `Basic realm="Bitbucket"`)
		http.Error(w, "authentication required", http.StatusUnauthorized)
		return
	}
	var repo *repository
	for _, candidate := range f.repos {
		if strings.EqualFold(candidate.project, chi.URLParam(r, "project")) && candidate.slug == chi.URLParam(r, "slug") {
			repo = candidate
			break
		}
	}
	allowed := repo != nil && repo.roles[user.name] >= Read && username == user.name
	f.mu.Unlock()
	if !allowed {
		http.NotFound(w, r)
		return
	}
	repo.repo.ServeUploadPack(w, r)
}
